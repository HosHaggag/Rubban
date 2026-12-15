package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
)

// A context name is not an identity: removing an import and importing another file with the same
// context name, or the user's own kubeconfig being rewritten (a cloud CLI pointing a context at a new
// cluster), keeps the name and changes the cluster or credentials behind it. Everything Rubban keeps
// per context name (the kubectl proxy, discovery, watches, the features' caches) must then be
// dropped, or reads keep going to the old cluster while kubectl writes follow the new file.
//
// identityBook remembers, per context, a digest of what the name resolves to, and the size and
// modification time of the kubeconfig files, so a change made outside Rubban is noticed within
// a few seconds without running kubectl while nothing changed.
type identityBook struct {
	mu     sync.Mutex
	stamp  string
	prints map[string]string // nil until the first successful read
}

// kubeconfigPaths lists the files kubectl reads, in order.
func (b *Backend) kubeconfigPaths() []string {
	v := b.kubecfgs.variable()
	if v == "" {
		v = os.Getenv("KUBECONFIG")
	}
	if v == "" {
		home, _ := os.UserHomeDir()
		return []string{filepath.Join(home, ".kube", "config")}
	}
	var out []string
	for _, p := range filepath.SplitList(v) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// fileStamp describes the files' paths, sizes and modification times; it changes when any of them
// is written, added, removed or reordered.
func fileStamp(paths []string) string {
	var sb strings.Builder
	for _, p := range paths {
		sb.WriteString(p)
		if fi, err := os.Stat(p); err == nil {
			fmt.Fprintf(&sb, "\x00%d\x00%d\n", fi.Size(), fi.ModTime().UnixNano())
		} else {
			sb.WriteString("\x00-\n")
		}
	}
	return sb.String()
}

// contextPrints maps every context of a merged, raw `kubectl config view` to a digest of what it
// resolves to: the context entry, its cluster and its user. An auth-provider's config is left out,
// because the provider rewrites its cached token there on its own and the proxy follows it anyway.
// The digests stay in memory and are compared only with each other.
func contextPrints(doc kobj.Obj) map[string]string {
	byName := func(key string) map[string]any {
		m := map[string]any{}
		for _, it := range kobj.ListOf(doc[key]) {
			item := kobj.ObjOf(it)
			if n := kobj.StrOf(item["name"]); n != "" {
				if _, seen := m[n]; !seen { // kubectl keeps the first definition of a name
					m[n] = item[strings.TrimSuffix(key, "s")]
				}
			}
		}
		return m
	}
	clusters, users := byName("clusters"), byName("users")
	out := map[string]string{}
	for _, it := range kobj.ListOf(doc["contexts"]) {
		item := kobj.ObjOf(it)
		name := kobj.StrOf(item["name"])
		if name == "" {
			continue
		}
		if _, seen := out[name]; seen {
			continue
		}
		c := kobj.ObjOf(item["context"])
		user := kobj.ObjOf(kobj.DeepCopy(users[kobj.StrOf(c["user"])]))
		if ap := kobj.ObjOf(user["auth-provider"]); len(ap) > 0 {
			user["auth-provider"] = kobj.Obj{"name": ap["name"]}
		}
		raw, _ := json.Marshal([]any{c, clusters[kobj.StrOf(c["cluster"])], user})
		sum := sha256.Sum256(raw)
		out[name] = hex.EncodeToString(sum[:])
	}
	return out
}

// changedContexts lists the names whose digest differs between two readings, including names that
// appeared or disappeared. With no earlier reading every name counts as changed.
func changedContexts(old, now map[string]string) []string {
	var out []string
	for name, p := range now {
		if q, ok := old[name]; !ok || q != p {
			out = append(out, name)
		}
	}
	for name := range old {
		if _, ok := now[name]; !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// checkIdentities reads the merged kubeconfig again when force is set or the files changed since
// the last reading, and forgets every context whose cluster or user is no longer what it was. It
// returns the names it forgot.
func (b *Backend) checkIdentities(ctx context.Context, force bool) []string {
	book := &b.identities
	book.mu.Lock()
	defer book.mu.Unlock()
	stamp := fileStamp(b.kubeconfigPaths())
	// Without a first reading (made by the contexts list, an import or a removal) there is nothing to
	// compare with, so the poll waits for one.
	if !force && (book.prints == nil || stamp == book.stamp) {
		return nil
	}
	res, err := b.Kube(ctx, []string{"config", "view", "--raw", "--output=json"}, RunOptions{Timeout: 20 * time.Second})
	if err != nil && ctx.Err() != nil {
		return nil // try again on the next call; nothing is known
	}
	var now map[string]string
	if err == nil {
		if doc, perr := parseObject(res, "kubectl"); perr == nil {
			now = contextPrints(doc)
		}
	}
	// A kubeconfig kubectl cannot load leaves no context it can vouch for: forget them all, so
	// nothing keeps talking to a cluster through a name that may no longer mean it.
	forgotten := changedContexts(book.prints, now)
	book.stamp, book.prints = stamp, now
	for _, name := range forgotten {
		b.forgetContext(name)
	}
	return forgotten
}

// watchIdentities checks the kubeconfig files every interval (default 3 seconds) until the backend
// closes.
func (b *Backend) watchIdentities(done <-chan struct{}, interval time.Duration) {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			b.checkIdentities(ctx, false)
			cancel()
		}
	}
}

// forgetContext drops everything kept for a context name: the proxy, discovery and watches in the
// live layer, the credential state, and the features' caches (their Forget hooks).
func (b *Backend) forgetContext(name string) {
	b.live.Forget(name)
	b.auth.mu.Lock()
	delete(b.auth.state, name)
	b.auth.mu.Unlock()
	for _, h := range hooks {
		if h.Forget != nil {
			h.Forget(b, name)
		}
	}
}

// ForgetKeys deletes the entries of a cache keyed by "<context>\x00<rest>" or by the context alone;
// features call it from their Forget hooks.
func ForgetKeys[V any](m map[string]V, kubeContext string) {
	prefix := kubeContext + "\x00"
	for k := range m {
		if k == kubeContext || strings.HasPrefix(k, prefix) {
			delete(m, k)
		}
	}
}
