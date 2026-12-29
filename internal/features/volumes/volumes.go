// Package volumes serves GET /api/volumes: how full every PersistentVolumeClaim of a cluster is,
// in bytes and inodes, read from each node's kubelet summary through the API server
// (/api/v1/nodes/<node>/proxy/stats/summary, which needs `get nodes/proxy`).
//
// It is built not to cost much on a big cluster: a node's summary is read at most once a minute
// (the answer is cached per node), at most summaryParallel at a time, each with a timeout, and a
// cluster where nodes/proxy is denied gets a quiet "not permitted" answer, remembered for a minute.
package volumes

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
)

const (
	summaryTTL      = time.Minute // a node's summary is read at most this often
	summaryParallel = 8           // nodes read at the same time
	summaryTimeout  = 8000        // ms per node
)

// Usage is one claim's filesystem usage as its kubelet reports it.
type Usage struct {
	Namespace      string   `json:"namespace"`
	Name           string   `json:"name"`
	Node           string   `json:"node"`
	UsedBytes      float64  `json:"usedBytes"`
	CapacityBytes  float64  `json:"capacityBytes"`
	AvailableBytes *float64 `json:"availableBytes,omitempty"` // 0 is a full volume; nil is not reported
	Inodes         float64  `json:"inodes,omitempty"`
	InodesUsed     float64  `json:"inodesUsed,omitempty"`
	InodesFree     float64  `json:"inodesFree,omitempty"`
	Time           string   `json:"time,omitempty"`
}

type nodeEntry struct {
	at     time.Time
	usage  []Usage
	err    error
	denied bool
}

type state struct {
	mu    sync.Mutex
	now   func() time.Time
	nodes map[string]nodeEntry // context \x00 node
	// refresh serialises the reads of one context, so two views asking at once read each node once.
	refresh map[string]*sync.Mutex
}

var states sync.Map // server.Cluster (the *server.Backend) -> *state

func stateOf(b server.Cluster) *state {
	if v, ok := states.Load(b); ok {
		return v.(*state)
	}
	v, _ := states.LoadOrStore(b, &state{now: time.Now, nodes: map[string]nodeEntry{}, refresh: map[string]*sync.Mutex{}})
	return v.(*state)
}

func (s *state) contextLock(kubeContext string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.refresh[kubeContext]
	if m == nil {
		m = &sync.Mutex{}
		s.refresh[kubeContext] = m
	}
	return m
}

func init() {
	// The kubeconfig behind a context name changed: its nodes' readings belong to the old cluster.
	server.RegisterHooks(server.Hooks{Forget: func(b *server.Backend, kubeContext string) {
		s := stateOf(b)
		s.mu.Lock()
		server.ForgetKeys(s.nodes, kubeContext)
		s.mu.Unlock()
	}})
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method == "GET" && q.Route == "/api/volumes" {
			v, err := routeVolumes(b, q)
			return v, 200, true, err
		}
		return nil, 0, false, nil
	})
}

func routeVolumes(b server.Cluster, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	raw, err := b.RawGet(q.Ctx, kubeContext, "/api/v1/nodes", server.RawOptions{Accept: server.MetadataOnlyAccept})
	if err != nil {
		if forbidden(err) {
			return kobj.Obj{"items": []Usage{}, "permitted": false, "message": "Your identity may not list nodes, so volume usage cannot be read."}, nil
		}
		return nil, err
	}
	var names []string
	for _, it := range kobj.ListOf(kobj.ObjOf(raw)["items"]) {
		if n := kobj.StrOf(kobj.ObjOf(kobj.ObjOf(it)["metadata"])["name"]); n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	s := stateOf(b)
	lock := s.contextLock(kubeContext)
	lock.Lock()
	defer lock.Unlock()
	now := s.now()
	entries := make([]nodeEntry, len(names))
	var stale []int
	s.mu.Lock()
	// Forget the nodes of this context that are gone, so a cluster whose nodes come and go does not
	// leave an entry behind for every node it ever had.
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[kubeContext+"\x00"+name] = true
	}
	for key := range s.nodes {
		if strings.HasPrefix(key, kubeContext+"\x00") && !present[key] {
			delete(s.nodes, key)
		}
	}
	for i, name := range names {
		e, ok := s.nodes[kubeContext+"\x00"+name]
		if ok && now.Sub(e.at) < summaryTTL {
			entries[i] = e
		} else {
			stale = append(stale, i)
		}
	}
	s.mu.Unlock()
	sem := make(chan struct{}, summaryParallel)
	var wg sync.WaitGroup
	for _, i := range stale {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-q.Ctx.Done():
				return
			}
			defer func() { <-sem }()
			e := readNode(b, q.Ctx, kubeContext, names[i])
			e.at = now
			if q.Ctx.Err() != nil {
				return // the request went away; do not remember a cancelled read
			}
			entries[i] = e
			s.mu.Lock()
			s.nodes[kubeContext+"\x00"+names[i]] = e
			s.mu.Unlock()
		}()
	}
	wg.Wait()
	if err := q.Ctx.Err(); err != nil {
		return nil, apierr.New("Request canceled", 499)
	}
	return assemble(names, entries), nil
}

// readNode reads one kubelet summary and keeps the volumes that belong to a claim.
func readNode(b server.Cluster, ctx context.Context, kubeContext, node string) nodeEntry {
	raw, err := b.RawGet(ctx, kubeContext, "/api/v1/nodes/"+textutil.EncodeURIComponent(node)+"/proxy/stats/summary", server.RawOptions{TimeoutMs: summaryTimeout})
	if err != nil {
		return nodeEntry{err: err, denied: forbidden(err)}
	}
	var out []Usage
	for _, p := range kobj.ListOf(kobj.ObjOf(raw)["pods"]) {
		for _, v := range kobj.ListOf(kobj.ObjOf(p)["volume"]) {
			vol := kobj.ObjOf(v)
			ref := kobj.ObjOf(vol["pvcRef"])
			name, namespace := kobj.StrOf(ref["name"]), kobj.StrOf(ref["namespace"])
			if name == "" || namespace == "" {
				continue
			}
			usage := Usage{Namespace: namespace, Name: name, Node: node,
				UsedBytes: number(vol["usedBytes"]), CapacityBytes: number(vol["capacityBytes"]),
				Inodes: number(vol["inodes"]), InodesUsed: number(vol["inodesUsed"]), InodesFree: number(vol["inodesFree"]), Time: kobj.StrOf(vol["time"])}
			if vol["availableBytes"] != nil {
				available := number(vol["availableBytes"])
				usage.AvailableBytes = &available
			}
			out = append(out, usage)
		}
	}
	return nodeEntry{usage: out}
}

// forbidden reports an RBAC refusal: a 403 through the live layer, or kubectl's "(Forbidden)".
func forbidden(err error) bool {
	return apierr.StatusOf(err) == 403 || strings.Contains(err.Error(), "(Forbidden)") || strings.Contains(err.Error(), " is forbidden: ")
}

func number(v any) float64 {
	if v == nil {
		return 0
	}
	if f := textutil.NumOf(v); f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return f
	}
	return 0
}

// assemble merges the nodes' answers: a claim mounted on several nodes (ReadWriteMany) appears once,
// with the fullest reading. A cluster where every node refused nodes/proxy is "not permitted".
func assemble(names []string, entries []nodeEntry) kobj.Obj {
	byClaim := map[string]Usage{}
	denied, failed := 0, 0
	var warnings []string
	for i, e := range entries {
		switch {
		case e.denied:
			denied++
		case e.err != nil:
			failed++
			if len(warnings) < 5 {
				warnings = append(warnings, names[i]+": "+textutil.FirstChars(apierr.FirstLine(apierr.ShortError(e.err)), 200))
			}
		}
		for _, u := range e.usage {
			key := u.Namespace + "/" + u.Name
			if old, ok := byClaim[key]; !ok || u.UsedBytes > old.UsedBytes {
				byClaim[key] = u
			}
		}
	}
	items := make([]Usage, 0, len(byClaim))
	for _, u := range byClaim {
		items = append(items, u)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})
	if warnings == nil {
		warnings = []string{}
	}
	out := kobj.Obj{"items": items, "permitted": true, "warnings": warnings, "nodes": len(names), "failedNodes": failed}
	if len(names) > 0 && denied == len(names) {
		out["permitted"] = false
		out["message"] = "Your identity may not read the kubelet summary (get nodes/proxy), so volume usage cannot be shown."
	}
	return out
}
