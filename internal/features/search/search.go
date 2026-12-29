// Package search is Ctrl+K: GET /api/search finds resources by name (and the app labels) in one
// cluster, through a per-kind index that is kept for twenty seconds.
package search

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/server"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Global search: GET /api/search finds resources by name (and the app labels) in one cluster. The UI asks
// once per cluster that has a tab open, so Ctrl+K reaches pods, deployments and services everywhere.
//
// It is built not to cost a big cluster much: a kind that a view keeps watching (Problems watches most of
// them in every open cluster) is read from that watch and not listed again, ConfigMaps and Secrets are
// listed by their metadata only, and a list once begun serves every search that waits for it.

const (
	searchMinLen   = 2
	searchMaxLen   = 64
	searchMaxLimit = 50
	searchDefault  = 20
	searchIndexTTL = 20 * time.Second
	searchParallel = 6
	searchReadTime = 2 * time.Minute // the longest one kind may take to list
)

// searchKind is a resource the search looks through, in result order.
type searchKind struct {
	resource string
	kind     string
}

var searchKinds = []searchKind{
	{"pods", "Pod"}, {"deployments", "Deployment"}, {"statefulsets", "StatefulSet"}, {"daemonsets", "DaemonSet"},
	{"jobs", "Job"}, {"cronjobs", "CronJob"}, {"services", "Service"}, {"ingresses", "Ingress"},
	{"configmaps", "ConfigMap"}, {"secrets", "Secret"}, {"persistentvolumeclaims", "PersistentVolumeClaim"},
	{"namespaces", "Namespace"}, {"nodes", "Node"},
}

var argoSearchKind = searchKind{"applications.argoproj.io", "Application"}

// searchedByName are the kinds of which only names and labels are searched, and whose objects are large.
var searchedByName = map[string]bool{"configmaps": true, "secrets": true}

// searchEntry is the small, secret-free record kept per object: names and one status word, never the
// object itself (a Secret's data is never copied).
type searchEntry struct {
	Resource  string `json:"resource"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	App       string `json:"app,omitempty"`
	Status    string `json:"status,omitempty"`
	// Matched says what matched when it was not the name: "IP 10.4.2.17", "image …/payments:4.3.0".
	Matched string `json:"matched,omitempty"`
	// Addresses (pod, node and Service IPs) and images, searched after the names; never sent.
	addresses []string
	images    []string
}

type kindIndex struct {
	mu      sync.Mutex
	at      time.Time
	entries []searchEntry
	reading *kindReading // the read in flight, or nil
}

// kindReading is one read of a kind, shared by every search that waits for it.
type kindReading struct {
	done    chan struct{}
	entries []searchEntry
	err     error
}

type searchIndex struct {
	mu sync.Mutex
	m  map[string]*kindIndex
}

// deps is what the search needs from the Backend: list reads, what the live layer watches already and
// whether the cluster has Argo CD.
type deps interface {
	server.Cluster
	server.Watches
	server.ArgoCDPresence
}

var indexes sync.Map // deps (the *server.Backend) -> *searchIndex

// indexFor returns the index of one Backend, created on first use. It lives for the Backend's
// lifetime, as the field on the Backend struct did before the search moved out.
func indexFor(b deps) *searchIndex {
	if v, ok := indexes.Load(b); ok {
		return v.(*searchIndex)
	}
	v, _ := indexes.LoadOrStore(b, &searchIndex{})
	return v.(*searchIndex)
}

// searchNow is replaced in tests to age the index.
var searchNow = time.Now

func (s *searchIndex) slot(key string) *kindIndex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*kindIndex{}
	}
	if s.m[key] == nil {
		s.m[key] = &kindIndex{}
	}
	return s.m[key]
}

func ratio(have, want any) string { return fmt.Sprintf("%s/%s", numString(have), numString(want)) }

func numString(v any) string {
	switch t := v.(type) {
	case float64:
		return fmt.Sprintf("%d", int64(t))
	case int64:
		return fmt.Sprintf("%d", t)
	case int:
		return fmt.Sprintf("%d", t)
	case interface{ String() string }:
		return t.String()
	}
	return "0"
}

func conditionTrue(item kobj.Obj, kind string) bool {
	for _, c := range kobj.ListOf(kobj.ObjOf(item["status"])["conditions"]) {
		cond := kobj.ObjOf(c)
		if kobj.StrOf(cond["type"]) == kind {
			return kobj.StrOf(cond["status"]) == "True"
		}
	}
	return false
}

// podWord is the word the Pods list's Status column shows (ui/status.js): Terminating, else the first
// container's waiting reason or failed termination reason (init containers first), else the phase.
func podWord(item, status kobj.Obj) string {
	if kobj.StrOf(kobj.ObjOf(item["metadata"])["deletionTimestamp"]) != "" {
		return "Terminating"
	}
	for _, list := range []any{status["initContainerStatuses"], status["containerStatuses"]} {
		for _, cs := range kobj.ListOf(list) {
			state := kobj.ObjOf(kobj.ObjOf(cs)["state"])
			reason := kobj.StrOf(kobj.ObjOf(state["waiting"])["reason"])
			terminated := kobj.ObjOf(state["terminated"])
			if reason == "" && len(terminated) > 0 && !zeroExit(terminated["exitCode"]) {
				if reason = kobj.StrOf(terminated["reason"]); reason == "" {
					reason = "Error"
				}
			}
			if reason != "" && reason != "ContainerCreating" && reason != "PodInitializing" {
				return reason
			}
		}
	}
	return kobj.StrOf(status["phase"])
}

// zeroExit reports an exit code of 0. Objects from the live layer carry numbers as json.Number, so a
// type check for float64 alone would call every finished container (a completed init container
// included) a failure.
func zeroExit(v any) bool {
	switch code := v.(type) {
	case json.Number:
		return code.String() == "0"
	case float64:
		return code == 0
	case int:
		return code == 0
	case int64:
		return code == 0
	}
	return false
}

// searchStatus is the short status text of a search result.
func searchStatus(resource string, item kobj.Obj) string {
	status := kobj.ObjOf(item["status"])
	spec := kobj.ObjOf(item["spec"])
	switch resource {
	case "pods":
		phase := podWord(item, status)
		statuses := kobj.ListOf(status["containerStatuses"])
		if len(statuses) == 0 {
			return phase
		}
		ready := 0
		for _, cs := range statuses {
			if r, _ := kobj.ObjOf(cs)["ready"].(bool); r {
				ready++
			}
		}
		return fmt.Sprintf("%s %d/%d", phase, ready, len(statuses))
	case "deployments", "statefulsets", "replicasets":
		want := spec["replicas"]
		if want == nil {
			want = 1.0
		}
		return ratio(orZero(status["readyReplicas"]), want) + " ready"
	case "daemonsets":
		return ratio(orZero(status["numberReady"]), orZero(status["desiredNumberScheduled"])) + " ready"
	case "jobs":
		if conditionTrue(item, "Failed") {
			return "Failed"
		}
		if conditionTrue(item, "Complete") {
			return "Complete"
		}
		return "Running"
	case "cronjobs":
		if s, _ := spec["suspend"].(bool); s {
			return "Suspended"
		}
		return "Scheduled"
	case "persistentvolumeclaims", "namespaces":
		return kobj.StrOf(status["phase"])
	case "nodes":
		if conditionTrue(item, "Ready") {
			return "Ready"
		}
		return "NotReady"
	case "applications.argoproj.io":
		syncState, health := kobj.StrOf(kobj.ObjOf(status["sync"])["status"]), kobj.StrOf(kobj.ObjOf(status["health"])["status"])
		return strings.TrimSpace(health + " " + syncState)
	}
	return ""
}

func orZero(v any) any {
	if v == nil {
		return 0.0
	}
	return v
}

func entriesOf(k searchKind, doc kobj.Obj) []searchEntry {
	var out []searchEntry
	for _, it := range kobj.ListOf(doc["items"]) {
		item := kobj.ObjOf(it)
		meta := kobj.ObjOf(item["metadata"])
		name := kobj.StrOf(meta["name"])
		if name == "" {
			continue
		}
		labels := kobj.ObjOf(meta["labels"])
		app := kobj.StrOf(labels["app"])
		if app == "" {
			app = kobj.StrOf(labels["app.kubernetes.io/name"])
		}
		e := searchEntry{Resource: k.resource, Kind: k.kind, Namespace: kobj.StrOf(meta["namespace"]), Name: name, App: app, Status: searchStatus(k.resource, item)}
		e.addresses, e.images = addressesOf(k.resource, item), imagesOf(k.resource, item)
		out = append(out, e)
	}
	return out
}

// addressesOf lists the IPs a person may paste from a log line: a pod's IPs, a node's addresses, a
// Service's cluster, external and load-balancer addresses. Secrets and the rest have none.
func addressesOf(resource string, item kobj.Obj) []string {
	spec, status := kobj.ObjOf(item["spec"]), kobj.ObjOf(item["status"])
	var out []string
	add := func(v any) {
		if s := kobj.StrOf(v); s != "" && s != "None" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	switch resource {
	case "pods":
		add(status["podIP"])
		for _, ip := range kobj.ListOf(status["podIPs"]) {
			add(kobj.ObjOf(ip)["ip"])
		}
	case "nodes":
		for _, a := range kobj.ListOf(status["addresses"]) {
			add(kobj.ObjOf(a)["address"])
		}
	case "services":
		add(spec["clusterIP"])
		for _, ip := range kobj.ListOf(spec["clusterIPs"]) {
			add(ip)
		}
		for _, ip := range kobj.ListOf(spec["externalIPs"]) {
			add(ip)
		}
		for _, in := range kobj.ListOf(kobj.ObjOf(status["loadBalancer"])["ingress"]) {
			add(kobj.ObjOf(in)["ip"])
			add(kobj.ObjOf(in)["hostname"])
		}
	}
	return out
}

// imagesOf lists the container images of a pod or a workload's pod template.
func imagesOf(resource string, item kobj.Obj) []string {
	podSpec := kobj.ObjOf(item["spec"])
	switch resource {
	case "pods":
	case "deployments", "statefulsets", "daemonsets", "jobs":
		podSpec = kobj.ObjOf(kobj.ObjOf(podSpec["template"])["spec"])
	case "cronjobs":
		podSpec = kobj.ObjOf(kobj.ObjOf(kobj.ObjOf(kobj.ObjOf(podSpec["jobTemplate"])["spec"])["template"])["spec"])
	default:
		return nil
	}
	var out []string
	for _, field := range []string{"containers", "initContainers"} {
		for _, c := range kobj.ListOf(podSpec[field]) {
			if img := kobj.StrOf(kobj.ObjOf(c)["image"]); img != "" && !slices.Contains(out, img) {
				out = append(out, img)
			}
		}
	}
	return out
}

// shortImage keeps the last two path parts of a long image name: "…/team/payments:4.3.0".
func shortImage(image string) string {
	parts := strings.Split(image, "/")
	if len(parts) <= 2 {
		return image
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}

// indexOf returns the (at most 20 s old) name index of one kind. Concurrent callers share one read, and
// that read goes on when the search that began it is dropped, as each key does to the one before it: the
// next search waits for the same read instead of starting over.
func indexOf(b deps, ctx context.Context, kubeContext string, k searchKind) ([]searchEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slot := indexFor(b).slot(kubeContext + "\x00" + k.resource)
	slot.mu.Lock()
	if !slot.at.IsZero() && searchNow().Sub(slot.at) < searchIndexTTL {
		defer slot.mu.Unlock()
		return slot.entries, nil
	}
	r := slot.reading
	if r == nil {
		r = &kindReading{done: make(chan struct{})}
		slot.reading = r
		go func() {
			readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), searchReadTime)
			defer cancel()
			r.entries, r.err = readKind(b, readCtx, kubeContext, k)
			slot.mu.Lock()
			if r.err == nil {
				slot.entries, slot.at = r.entries, searchNow()
			}
			slot.reading = nil
			slot.mu.Unlock()
			close(r.done)
		}()
	}
	slot.mu.Unlock()
	select {
	case <-r.done:
		return r.entries, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readKind reads one kind for the index, from a watch that is open on it if there is one.
func readKind(b deps, ctx context.Context, kubeContext string, k searchKind) ([]searchEntry, error) {
	if doc, ok := b.Watched(ctx, kubeContext, k.resource); ok {
		return entriesOf(k, doc), nil
	}
	doc, err := b.ListObjects(ctx, kubeContext, k.resource, "*", server.ListOptions{MetadataOnly: searchedByName[k.resource]})
	if err != nil {
		return nil, err
	}
	return entriesOf(k, doc), nil
}

// matchRank is 0 for a prefix, 1 for the start of a word (after - _ . / : or a space), 2 for any other
// substring, and -1 for no match. Both sides are lower-case.
func matchRank(text, needle string) int {
	rank := -1
	for from := 0; from < len(text); {
		i := strings.Index(text[from:], needle)
		if i < 0 {
			break
		}
		at := from + i
		switch {
		case at == 0:
			return 0
		case strings.ContainsRune("-_./: ", rune(text[at-1])):
			rank = 1
		case rank < 0:
			rank = 2
		}
		from = at + 1
	}
	return rank
}

// rankEntry scores an entry (lower is better): a name match beats a label match of the same quality
// (0 to 5); an address that equals or starts with the text comes next (6), an image last (7 to 9).
// matched says what matched when it was not the name or the app label.
func rankEntry(e searchEntry, needle string) (rank int, matched string) {
	best := -1
	if r := matchRank(strings.ToLower(e.Name), needle); r >= 0 {
		best = r * 2
	}
	if e.App != "" {
		if r := matchRank(strings.ToLower(e.App), needle); r >= 0 && (best < 0 || r*2+1 < best) {
			best = r*2 + 1
		}
	}
	if best >= 0 {
		return best, ""
	}
	for _, a := range e.addresses {
		if strings.HasPrefix(strings.ToLower(a), needle) {
			return 6, "IP " + a
		}
	}
	for _, img := range e.images {
		if r := matchRank(strings.ToLower(img), needle); r >= 0 {
			return 7 + r, "image " + shortImage(img)
		}
	}
	return -1, ""
}

type searchHit struct {
	entry searchEntry
	rank  int
	order int // position of the kind in searchKinds
}

// searchEntries ranks matches: prefix, then word boundary, then substring; shorter names first; then
// kind order and name. It returns at most limit of them and whether more matched.
func searchEntries(entries [][]searchEntry, query string, limit int) ([]searchEntry, bool) {
	needle := strings.ToLower(strings.TrimSpace(query))
	var hits []searchHit
	for order, list := range entries {
		for _, e := range list {
			if r, matched := rankEntry(e, needle); r >= 0 {
				e.Matched = matched
				hits = append(hits, searchHit{e, r, order})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if len(a.entry.Name) != len(b.entry.Name) {
			return len(a.entry.Name) < len(b.entry.Name)
		}
		if a.order != b.order {
			return a.order < b.order
		}
		if a.entry.Name != b.entry.Name {
			return a.entry.Name < b.entry.Name
		}
		return a.entry.Namespace < b.entry.Namespace
	})
	truncated := len(hits) > limit
	if truncated {
		hits = hits[:limit]
	}
	out := make([]searchEntry, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.entry)
	}
	return out, truncated
}

func routeSearch(b deps, q *server.Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	query, err := validate.Text(q.Q("q"), "search text")
	if err != nil {
		return nil, 0, err
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(query)); n < searchMinLen || n > searchMaxLen {
		return nil, 0, apierr.Bad(fmt.Sprintf("Search text must be %d to %d characters", searchMinLen, searchMaxLen))
	}
	limit, err := validate.Integer(q.Q("limit"), "limit", 1, searchMaxLimit, validate.Fallback(searchDefault))
	if err != nil {
		return nil, 0, err
	}
	kinds := append([]searchKind{}, searchKinds...)
	if b.HasArgoCD(q.Ctx, kubeContext) {
		kinds = append(kinds, argoSearchKind)
	}
	if kinds, err = narrowSearchKinds(kinds, q.Query["kinds"]); err != nil {
		return nil, 0, err
	} else if len(kinds) == 0 {
		return kobj.Obj{"results": []searchEntry{}, "truncated": false, "failed": []kobj.Obj{}}, 200, nil
	}
	lists := make([][]searchEntry, len(kinds))
	errs := make([]error, len(kinds))
	sem := make(chan struct{}, searchParallel)
	var wg sync.WaitGroup
	for i, k := range kinds {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			lists[i], errs[i] = indexOf(b, q.Ctx, kubeContext, k)
		}()
	}
	wg.Wait()
	failed, first := 0, error(nil)
	for _, e := range errs {
		if e != nil {
			failed++
			if first == nil {
				first = e
			}
		}
	}
	// Nothing to search is an error. A kind that failed is named, or its objects would look as if they
	// did not exist.
	if failed == len(kinds) {
		return nil, 0, first
	}
	results, truncated := searchEntries(lists, query, int(limit))
	unread := []kobj.Obj{}
	for i, e := range errs {
		if e != nil && !leftOut(e) {
			unread = append(unread, kobj.Obj{"resource": kinds[i].resource, "error": apierr.FirstLine(apierr.ShortError(e))})
		}
	}
	return kobj.Obj{"results": results, "truncated": truncated, "failed": unread}, 200, nil
}

// leftOut reports a kind the search does without and does not mention: the identity may not list it, or
// the cluster does not have it. kubectl, which reads the lists when there is no live layer, says so in
// words only.
func leftOut(err error) bool {
	if status := apierr.StatusOf(err); status == 403 || status == 404 {
		return true
	}
	text := err.Error()
	return strings.Contains(text, "(Forbidden)") || strings.Contains(text, " is forbidden: ") || strings.Contains(text, "doesn't have a resource type")
}

func init() {
	// The kubeconfig behind a context name changed: its index lists the old cluster's objects.
	server.RegisterHooks(server.Hooks{Forget: func(b *server.Backend, kubeContext string) {
		s := indexFor(b)
		s.mu.Lock()
		server.ForgetKeys(s.m, kubeContext)
		s.mu.Unlock()
	}})
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "GET" || q.Route != "/api/search" {
			return nil, 0, false, nil
		}
		v, status, err := routeSearch(b, q)
		return v, status, true, err
	})
}
