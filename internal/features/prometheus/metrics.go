package prometheus

import (
	"context"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/server"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
)

func init() {
	// The kubeconfig behind a context name changed: the Prometheus found and the kubelets that
	// failed were the old cluster's.
	server.RegisterHooks(server.Hooks{Forget: func(b *server.Backend, kubeContext string) {
		st := stateOf(b)
		st.mu.Lock()
		server.ForgetKeys(st.kubelet, kubeContext)
		server.ForgetKeys(st.prom, kubeContext)
		st.mu.Unlock()
	}})
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method == "GET" && q.Route == "/api/metrics" {
			v, status, err := routeMetrics(b, q)
			return v, status, true, err
		}
		return nil, 0, false, nil
	})
}

const (
	metricsNodesPath    = "/apis/metrics.k8s.io/v1beta1/nodes"
	kubeletFailureTTL   = 60 * time.Second
	kubeletMaxNodes     = 20
	kubeletRequestLimit = 8000 // ms
)

type kubeletFailure struct {
	until  time.Time
	reason string
}

// metricsResponse is the /api/metrics payload while it is being assembled.
type metricsResponse struct {
	nodes, pods  kobj.Obj
	warnings     []string
	missingNodes kobj.Obj
}

func (r *metricsResponse) items(doc kobj.Obj) []any { return kobj.ListOf(doc["items"]) }

// nodeNames lists node names through a metadata-only request (a full list when only kubectl is available).
func nodeNames(b deps, ctx context.Context, kubeContext string) ([]string, error) {
	raw, err := b.RawGet(ctx, kubeContext, "/api/v1/nodes", server.RawOptions{Accept: server.MetadataOnlyAccept})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, it := range kobj.ListOf(kobj.ObjOf(raw)["items"]) {
		if n := kobj.StrOf(kobj.ObjOf(kobj.ObjOf(it)["metadata"])["name"]); n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

func routeMetrics(b deps, q *server.Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, 0, err
	}
	podPath := "/apis/metrics.k8s.io/v1beta1/pods"
	if namespace != "" && namespace != "*" {
		podPath = "/apis/metrics.k8s.io/v1beta1/namespaces/" + textutil.EncodeURIComponent(namespace) + "/pods"
	}
	var (
		wg          sync.WaitGroup
		nodesRaw    any
		podsRaw     any
		names       []string
		nodesErr    error
		podsErr     error
		namesErr    error
		readRawInto = func(path string, out *any, outErr *error) {
			defer wg.Done()
			*out, *outErr = b.RawGet(q.Ctx, kubeContext, path, server.RawOptions{})
		}
	)
	wg.Add(3)
	go readRawInto(metricsNodesPath, &nodesRaw, &nodesErr)
	go readRawInto(podPath, &podsRaw, &podsErr)
	go func() {
		defer wg.Done()
		names, namesErr = nodeNames(b, q.Ctx, kubeContext)
	}()
	wg.Wait()

	resp := &metricsResponse{nodes: kobj.Obj{"items": []any{}}, pods: kobj.Obj{"items": []any{}}, warnings: []string{}, missingNodes: kobj.Obj{}}
	for i, label := range []string{"nodes", "pods"} {
		value, rerr := nodesRaw, nodesErr
		if i == 1 {
			value, rerr = podsRaw, podsErr
		}
		if rerr == nil {
			doc, ok := value.(kobj.Obj)
			if !ok {
				rerr = apierr.New("Kubernetes metrics API returned invalid JSON", 502)
			} else if i == 0 {
				resp.nodes = doc
			} else {
				resp.pods = doc
			}
		}
		if rerr != nil {
			resp.warnings = append(resp.warnings, label+" metrics unavailable: "+apierr.ShortError(rerr))
		}
	}
	// metrics-server leaves out nodes it failed to scrape (and their pods). Read those from the
	// kubelet through the API server so a single slow node does not disappear from every total.
	if nodesErr == nil && namesErr == nil {
		reported := map[string]bool{}
		for _, it := range resp.items(resp.nodes) {
			reported[kobj.StrOf(kobj.ObjOf(kobj.ObjOf(it)["metadata"])["name"])] = true
		}
		var missing []string
		for _, n := range names {
			if !reported[n] {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			kubeletUsage(b, q.Ctx, kubeContext, missing, namespace, resp)
		}
	}
	return kobj.Obj{"nodes": resp.nodes, "pods": resp.pods, "warnings": resp.warnings, "missingNodes": resp.missingNodes}, 200, nil
}

// field reads a number the way Number(object[key]) does: absent is NaN, null is 0.
func sampleNumber(m kobj.Obj, key string) float64 {
	v, ok := m[key]
	if !ok {
		return math.NaN()
	}
	return textutil.NumOf(v)
}

func roundedUnits(v any, suffix string) string {
	n := textutil.NumOf(v)
	if math.IsNaN(n) {
		n = 0
	}
	return strconv.FormatFloat(math.Max(0, math.Round(n)), 'f', 0, 64) + suffix
}

// kubeletUsage fills in usage for nodes metrics-server left out, read from each kubelet's summary API
// through the API server (needs nodes/proxy). Failures are remembered for a minute so a broken kubelet
// is not asked again on every refresh.
func kubeletUsage(b deps, ctx context.Context, kubeContext string, names []string, namespace string, resp *metricsResponse) {
	st := stateOf(b)
	now := st.now()
	known := map[string]bool{}
	for _, it := range resp.items(resp.pods) {
		meta := kobj.ObjOf(kobj.ObjOf(it)["metadata"])
		known[kobj.StrOf(meta["namespace"])+"/"+kobj.StrOf(meta["name"])] = true
	}
	if len(names) > kubeletMaxNodes {
		names = names[:kubeletMaxNodes]
	}
	type outcome struct {
		node    kobj.Obj
		pods    []any
		reason  string
		skipped bool
	}
	results := make([]outcome, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := kubeContext + "\x00" + name
			st.mu.Lock()
			failure, failed := st.kubelet[key]
			st.mu.Unlock()
			if failed && failure.until.After(now) {
				results[i].reason = failure.reason
				return
			}
			apiPath := "/api/v1/nodes/" + textutil.EncodeURIComponent(name) + "/proxy/stats/summary?only_cpu_and_memory=true"
			node, pods, err := readKubeletSummary(b, ctx, kubeContext, name, apiPath, namespace, known)
			if err != nil {
				if ctx.Err() != nil {
					results[i].skipped = true
					return
				}
				reason := "metrics-server has no sample for this node, and its kubelet could not be read: " + textutil.FirstChars(apierr.FirstLine(apierr.ShortError(err)), 300)
				st.mu.Lock()
				st.kubelet[key] = kubeletFailure{until: now.Add(kubeletFailureTTL), reason: reason}
				st.mu.Unlock()
				results[i].reason = reason
				return
			}
			st.mu.Lock()
			delete(st.kubelet, key)
			st.mu.Unlock()
			results[i].node, results[i].pods = node, pods
		}()
	}
	wg.Wait()
	nodeItems := append([]any{}, resp.items(resp.nodes)...)
	podItems := append([]any{}, resp.items(resp.pods)...)
	for i, r := range results {
		switch {
		case r.skipped:
		case r.node != nil:
			nodeItems = append(nodeItems, r.node)
			podItems = append(podItems, r.pods...)
		default:
			resp.missingNodes[names[i]] = r.reason
		}
	}
	resp.nodes = withItems(resp.nodes, nodeItems)
	resp.pods = withItems(resp.pods, podItems)
}

func withItems(doc kobj.Obj, items []any) kobj.Obj {
	out := kobj.Obj{}
	for k, v := range doc {
		out[k] = v
	}
	out["items"] = items
	return out
}

// readKubeletSummary reads one node's summary and converts it to metrics-server's item format.
func readKubeletSummary(b deps, ctx context.Context, kubeContext, name, apiPath, namespace string, known map[string]bool) (kobj.Obj, []any, error) {
	raw, err := b.RawGet(ctx, kubeContext, apiPath, server.RawOptions{TimeoutMs: kubeletRequestLimit})
	if err != nil {
		return nil, nil, err
	}
	summary := kobj.ObjOf(raw)
	node := kobj.ObjOf(summary["node"])
	cpu, memory := kobj.ObjOf(node["cpu"]), kobj.ObjOf(node["memory"])
	cpuN, memN := sampleNumber(cpu, "usageNanoCores"), sampleNumber(memory, "workingSetBytes")
	if math.IsNaN(cpuN) || math.IsInf(cpuN, 0) || math.IsNaN(memN) || math.IsInf(memN, 0) {
		return nil, nil, apierr.New("the kubelet summary has no CPU or memory sample", 502)
	}
	nodeItem := kobj.Obj{"metadata": kobj.Obj{"name": name}, "usage": kobj.Obj{"cpu": roundedUnits(cpu["usageNanoCores"], "n"), "memory": roundedUnits(memory["workingSetBytes"], "")}, "source": "kubelet"}
	if textutil.Truthy(cpu["time"]) {
		nodeItem["timestamp"] = cpu["time"]
	} else if memory["time"] != nil {
		nodeItem["timestamp"] = memory["time"]
	}
	var pods []any
	for _, p := range kobj.ListOf(summary["pods"]) {
		pod := kobj.ObjOf(p)
		ref := kobj.ObjOf(pod["podRef"])
		refName, refNamespace := kobj.StrOf(ref["name"]), kobj.StrOf(ref["namespace"])
		if refName == "" || (namespace != "" && namespace != "*" && refNamespace != namespace) || known[refNamespace+"/"+refName] {
			continue
		}
		var containers []any
		for _, c := range kobj.ListOf(pod["containers"]) {
			container := kobj.ObjOf(c)
			if container["cpu"] == nil && container["memory"] == nil {
				continue
			}
			ccpu, cmem := kobj.ObjOf(container["cpu"]), kobj.ObjOf(container["memory"])
			containers = append(containers, kobj.Obj{"name": container["name"], "usage": kobj.Obj{"cpu": roundedUnits(ccpu["usageNanoCores"], "n"), "memory": roundedUnits(cmem["workingSetBytes"], "")}})
		}
		if len(containers) > 0 {
			item := kobj.Obj{"metadata": kobj.Obj{"name": refName, "namespace": refNamespace}, "containers": containers, "source": "kubelet"}
			if t := kobj.ObjOf(pod["cpu"])["time"]; t != nil {
				item["timestamp"] = t
			}
			pods = append(pods, item)
		}
	}
	return nodeItem, pods, nil
}
