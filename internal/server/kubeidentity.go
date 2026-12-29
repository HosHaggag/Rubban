package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	mu      sync.Mutex
	stamp   string                     // the files as of the last reading that kubectl could load
	pending string                     // a newer stamp seen once, read when it holds for another poll
	prints  map[string]contextIdentity // nil until the first reading
	movedMu sync.Mutex                 // guards moved and servers, so ServerAt never waits for a reading
	moved   map[string]chan struct{}   // closed when the server behind the name changes (ServerAt)
	servers map[string]string          // context -> server digest of the last reading (nil before it)
}

// contextIdentity is what a context name resolves to, as two digests: the server (the context entry
// and its cluster) and the credentials (its user entry).
type contextIdentity struct {
	Server, User string
}

// kubeconfigPaths lists the files kubectl reads, in order.
func (b *Backend) kubeconfigPaths() []string {
	if v := b.kubecfgs.variable(); v != "" {
		return filepath.SplitList(v)
	}
	return basePaths()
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

// contextPrints maps every context of a merged, raw `kubectl config view` to digests of what it
// resolves to: the context entry and its cluster, and its user. An auth-provider's config is left
// out, because the provider rewrites its cached token there on its own and the proxy follows it
// anyway. The digests stay in memory and are compared only with each other.
func contextPrints(doc kobj.Obj) map[string]contextIdentity {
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
	digest := func(v any) string {
		raw, _ := json.Marshal(v)
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}
	out := map[string]contextIdentity{}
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
		// The default namespace is not part of where the context leads: kubens and
		// `kubectl config set-context --namespace` rewrite only that. Nor are extensions, the notes of
		// other programs: minikube writes the time of each start there.
		cluster := kobj.ObjOf(clusters[kobj.StrOf(c["cluster"])])
		where, reached := without(c, "namespace", "extensions"), without(cluster, "extensions")
		user := kobj.ObjOf(kobj.DeepCopy(users[kobj.StrOf(c["user"])]))
		if ap := kobj.ObjOf(user["auth-provider"]); len(ap) > 0 {
			user["auth-provider"] = kobj.Obj{"name": ap["name"]}
		}
		out[name] = contextIdentity{Server: digest([]any{where, reached}), User: digest([]any{user, execSettings(cluster)})}
	}
	return out
}

func without(o kobj.Obj, drop ...string) kobj.Obj {
	out := kobj.Obj{}
	for key, value := range o {
		if !slices.Contains(drop, key) {
			out[key] = value
		}
	}
	return out
}

// execSettings is the one extension of a cluster entry that client-go reads: it is handed to the user's
// sign-in command.
func execSettings(cluster kobj.Obj) any {
	for _, it := range kobj.ListOf(cluster["extensions"]) {
		if e := kobj.ObjOf(it); kobj.StrOf(e["name"]) == "client.authentication.k8s.io/exec" {
			return e["extension"]
		}
	}
	return nil
}

// changedContexts compares two readings. moved lists the names whose server differs, including
// names that appeared or disappeared (with no earlier reading every name counts); refreshed lists
// the names that kept their server and got new credentials (a token or certificate rewritten in
// place).
func changedContexts(old, now map[string]contextIdentity) (moved, refreshed []string) {
	for name, p := range now {
		q, ok := old[name]
		switch {
		case !ok || q.Server != p.Server:
			moved = append(moved, name)
		case q.User != p.User:
			refreshed = append(refreshed, name)
		}
	}
	for name := range old {
		if _, ok := now[name]; !ok {
			moved = append(moved, name)
		}
	}
	sort.Strings(moved)
	sort.Strings(refreshed)
	return moved, refreshed
}

// checkIdentities reads the merged kubeconfig again when force is set or the files changed since
// the last reading, forgets every context whose server is no longer what it was, and restarts the
// proxy of every context whose credentials alone changed. It returns the names it forgot.
//
// Without force a change is read only once the files have held still for one poll, so a file caught
// between an editor's truncate and write is not read. A kubeconfig kubectl cannot load (half written,
// or locked by its writer on Windows) is not a reading: nothing is forgotten, and every second poll
// reads the files again until kubectl loads them, whether they change once more or not.
func (b *Backend) checkIdentities(ctx context.Context, force bool) []string {
	moved, _ := b.readIdentities(ctx, force)
	return moved
}

// readIdentities is checkIdentities that also returns the merged kubeconfig it read (raw: it stays
// in the backend), or nil when it read none.
func (b *Backend) readIdentities(ctx context.Context, force bool) ([]string, kobj.Obj) {
	book := &b.identities
	book.mu.Lock()
	defer book.mu.Unlock()
	stamp := fileStamp(b.kubeconfigPaths())
	if !force {
		// Without a first reading (made by the contexts list, an import or a removal) there is
		// nothing to compare with, so the poll waits for one.
		if book.prints == nil || stamp == book.stamp {
			book.pending = ""
			return nil, nil
		}
		if stamp != book.pending {
			book.pending = stamp
			return nil, nil
		}
	}
	book.pending = ""
	res, err := b.Kube(ctx, []string{"config", "view", "--raw", "--output=json"}, RunOptions{Timeout: 20 * time.Second})
	var runErr *RunError
	if err != nil && (ctx.Err() != nil || !errors.As(err, &runErr)) {
		return nil, nil // cancelled, timed out or kubectl missing: nothing is known, try again on the next call
	}
	var doc kobj.Obj
	if err == nil {
		doc, err = parseObject(res, "kubectl")
	}
	if err != nil {
		// The stamp stays that of the last good reading, so the poll reads these files again.
		if book.prints == nil {
			book.prints = map[string]contextIdentity{}
		}
		return nil, nil
	}
	now := contextPrints(doc)
	moved, refreshed := changedContexts(book.prints, now)
	book.stamp, book.prints = stamp, now
	servers := make(map[string]string, len(now))
	for name, p := range now {
		servers[name] = p.Server
	}
	book.movedMu.Lock()
	book.servers = servers
	for _, name := range moved {
		if ch := book.moved[name]; ch != nil {
			close(ch)
			delete(book.moved, name)
		}
	}
	book.movedMu.Unlock()
	for _, name := range moved {
		b.forgetContext(name)
	}
	for _, name := range refreshed {
		b.reconnectContext(name)
	}
	return moved, doc
}

// ServerAt returns what the server behind a context name is now, as a digest that means something
// only next to another ServerAt digest ("" before the first reading of the kubeconfig, "gone" when
// the name is not in it), and a channel closed at the next change of that server. New credentials
// for the same server are not a change. It never waits for a reading in progress.
func (b *Backend) ServerAt(kubeContext string) (string, <-chan struct{}) {
	book := &b.identities
	book.movedMu.Lock()
	defer book.movedMu.Unlock()
	if book.moved == nil {
		book.moved = map[string]chan struct{}{}
	}
	ch := book.moved[kubeContext]
	if ch == nil {
		ch = make(chan struct{})
		book.moved[kubeContext] = ch
	}
	server := ""
	if book.servers != nil {
		if server = book.servers[kubeContext]; server == "" {
			server = "gone"
		}
	}
	return server, ch
}

// ServerNow is ServerAt's digest as the kubeconfig says it at this moment: it reads the kubeconfig
// when it was never read (forwards restored at start come before the first contexts list) or when
// its files changed since the last reading. A kubectl about to be started by a context's name reads
// the new files, so the answer of the last look at the old ones is not good enough there.
func (b *Backend) ServerNow(ctx context.Context, kubeContext string) string {
	book := &b.identities
	book.mu.Lock()
	stale := book.prints == nil || fileStamp(b.kubeconfigPaths()) != book.stamp
	book.mu.Unlock()
	if stale {
		b.checkIdentities(ctx, true)
	}
	server, _ := b.ServerAt(kubeContext)
	return server
}

// FollowServer reports, until ctx ends, whether the server behind kubeContext is another one than
// when it was called: report(true) when the name comes to mean another cluster (or leaves the
// kubeconfig), report(false) when it means the first one again. A session that stays connected
// (an exec terminal, a log stream) runs it beside the connection and tells the user. Called before
// the first reading, the first reading sets what "the first one" is.
func (b *Backend) FollowServer(ctx context.Context, kubeContext string, report func(moved bool)) {
	base, changed := b.ServerAt(kubeContext)
	moved := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
		var now string
		now, changed = b.ServerAt(kubeContext)
		if base == "" {
			base = now
			continue
		}
		if m := now != base; m != moved {
			moved = m
			report(m)
		}
	}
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
	b.forgetAuth(name)
	for _, h := range hooks {
		if h.Forget != nil {
			h.Forget(b, name)
		}
	}
}

// reconnectContext follows credentials rewritten in place: the proxy restarts with them and the
// credential state and the features' caches go, while watches resume on the new proxy without
// listing again, so the lists do not reload.
func (b *Backend) reconnectContext(name string) {
	b.live.Invalidate(name)
	b.forgetAuth(name)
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
