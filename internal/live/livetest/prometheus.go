package livetest

import (
	"hash/fnv"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A fake Prometheus behind the API server's service proxy (SeedPrometheus), enough for Rubban's
// Metrics tabs and Rightsizing's history: the Service monitoring/prometheus-operated, and its
// /api/v1/query and /api/v1/query_range answers. It is not a PromQL engine. It finds the first
// series name it knows in the query and that name's label matchers, builds the series from the
// stored objects (the same usage metrics.k8s.io reports, requests and limits from the pod specs,
// allocatable from the nodes), and aggregates them the way the query's outer shape asks:
// sum(...) and count(...) give one series, "<op> by (labels)" one per group ("max by (namespace,
// pod, container)" over a window is Rightsizing's 95th percentile and peak, a fifth above the
// current usage), and
// "time() - min_over_time(timestamp(...))" the history it holds. CPU and memory follow a daily wave
// (a fifth up and down, one rhythm for the cluster) so a chart has a shape. A name it does not know gives an empty result, as a
// Prometheus without that series does.

const (
	MonitoringNamespace = "monitoring"
	PrometheusService   = "prometheus-operated"
	PrometheusPort      = 9090
)

var (
	promPathRE    = regexp.MustCompile(`^/api/v1/namespaces/` + MonitoringNamespace + `/services/(?:https?:)?` + PrometheusService + `(?::(?:web|9090))?/proxy/api/v1/(query|query_range)$`)
	promNameRE    = regexp.MustCompile(`[a-zA-Z_:][a-zA-Z0-9_:]*`)
	promMatcherRE = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|!~|!=|=)\s*"((?:[^"\\]|\\.)*)"`)
	// The matchers in braces: a } inside a quoted value (a pattern may hold {5,10}) does not end them.
	promBracesRE = regexp.MustCompile(`^\{((?:[^"}]|"(?:[^"\\]|\\.)*")*)\}`)
	promByRE     = regexp.MustCompile(`^\s*(sum|max|min|avg|count)\s+by\s*\(([^)]*)\)`)
)

// SeedPrometheus adds the monitoring namespace, a Prometheus pod and the Service Rubban detects,
// and turns on the query answers. history is how far back the fake's data reaches (0 = 9 days).
func SeedPrometheus(s *Server, now time.Time, history time.Duration) {
	if history <= 0 {
		history = 9 * 24 * time.Hour
	}
	s.seed(Object{"kind": "Namespace", "apiVersion": "v1", "metadata": Object{"name": MonitoringNamespace, "uid": "uid-ns-" + MonitoringNamespace, "creationTimestamp": "2026-10-01T08:00:00Z"}, "status": Object{"phase": "Active"}})
	labels := Object{"app.kubernetes.io/name": "prometheus", "prometheus": "k8s"}
	pod := Pod(MonitoringNamespace, "prometheus-k8s-0", 1)
	meta := pod["metadata"].(Object)
	meta["labels"] = labels
	meta["uid"] = "uid-pod-prometheus-k8s-0"
	delete(meta, "ownerReferences")
	pod["apiVersion"] = "v1"
	spec := pod["spec"].(Object)
	spec["serviceAccountName"] = "prometheus-k8s"
	spec["containers"] = []any{Object{"name": "prometheus", "image": "quay.io/prometheus/prometheus:v3.5.0",
		"ports":     []any{Object{"name": "web", "containerPort": PrometheusPort, "protocol": "TCP"}},
		"resources": Object{"requests": Object{"cpu": "200m", "memory": "400Mi"}, "limits": Object{"memory": "2Gi"}}}}
	delete(spec, "initContainers")
	delete(spec, "volumes")
	st := pod["status"].(Object)
	st["containerStatuses"] = []any{Object{"name": "prometheus", "ready": true, "restartCount": 0, "image": "quay.io/prometheus/prometheus:v3.5.0", "started": true,
		"state": Object{"running": Object{"startedAt": "2026-11-01T08:00:00Z"}}, "lastState": Object{}}}
	delete(st, "initContainerStatuses")
	s.seed(pod)
	s.seed(Object{"kind": "Service", "apiVersion": "v1",
		"metadata": Object{"name": PrometheusService, "namespace": MonitoringNamespace, "uid": "uid-svc-prometheus-operated", "creationTimestamp": "2026-10-01T08:00:00Z", "labels": Object{"operated-prometheus": "true"}},
		"spec":     Object{"clusterIP": "None", "type": "ClusterIP", "selector": Object{"app.kubernetes.io/name": "prometheus"}, "ports": []any{Object{"name": "web", "port": PrometheusPort, "protocol": "TCP", "targetPort": "web"}}}})
	s.mu.Lock()
	s.prometheus = history
	s.mu.Unlock()
}

// promRow is one series before aggregation: its labels and its value now (wave says whether it
// follows the daily wave).
type promRow struct {
	labels map[string]string
	value  float64
	wave   bool
}

type promMatcher struct {
	label, op, value string
	re               *regexp.Regexp
}

func (m promMatcher) matches(labels map[string]string) bool {
	v := labels[m.label]
	switch m.op {
	case "=":
		return v == m.value
	case "!=":
		return v != m.value
	case "=~":
		return m.re != nil && m.re.MatchString(v)
	default: // !~
		return m.re == nil || !m.re.MatchString(v)
	}
}

// promSelector finds the first known series name in q and its matchers. ok is false when the
// query names no series the fake serves.
func promSelector(q string) (name string, matchers []promMatcher, ok bool) {
	for _, loc := range promNameRE.FindAllStringIndex(q, -1) {
		candidate := q[loc[0]:loc[1]]
		if !promKnown(candidate) {
			continue
		}
		rest := strings.TrimLeft(q[loc[1]:], " ")
		if strings.HasPrefix(rest, "{") {
			braces := promBracesRE.FindStringSubmatch(rest)
			if braces == nil {
				return "", nil, false
			}
			for _, m := range promMatcherRE.FindAllStringSubmatch(braces[1], -1) {
				value := strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(m[3])
				pm := promMatcher{label: m[1], op: m[2], value: value}
				if m[2] == "=~" || m[2] == "!~" {
					pm.re, _ = regexp.Compile("^(?:" + value + ")$")
				}
				matchers = append(matchers, pm)
			}
		}
		return candidate, matchers, true
	}
	return "", nil, false
}

func promKnown(name string) bool {
	switch name {
	case "container_cpu_usage_seconds_total", "container_memory_working_set_bytes", "container_cpu_cfs_throttled_seconds_total",
		"container_network_receive_bytes_total", "container_network_transmit_bytes_total", "container_fs_reads_bytes_total", "container_fs_writes_bytes_total",
		"kube_pod_container_resource_requests", "kube_pod_container_resource_limits", "kube_node_status_allocatable", "kube_pod_info",
		"kube_pod_container_status_restarts_total":
		return true
	}
	return false
}

// promRows builds the series of one name from the store. Needs s.mu.
func (s *Server) promRows(name string) []promRow {
	var rows []promRow
	podLabels := func(pod Object, container string) map[string]string {
		m := pod["metadata"].(Object)
		node, _ := pod["spec"].(Object)["nodeName"].(string)
		ns, _ := m["namespace"].(string)
		n, _ := m["name"].(string)
		return map[string]string{"namespace": ns, "pod": n, "container": container, "node": node, "instance": node + ":10250", "id": "/kubepods/" + ns + "/" + n + "/" + container}
	}
	switch name {
	case "container_cpu_usage_seconds_total", "container_memory_working_set_bytes", "container_cpu_cfs_throttled_seconds_total",
		"container_network_receive_bytes_total", "container_network_transmit_bytes_total", "container_fs_reads_bytes_total", "container_fs_writes_bytes_total":
		of := func(c containerUse) float64 {
			switch name {
			case "container_cpu_usage_seconds_total":
				return float64(c.cpuMilli) / 1000
			case "container_memory_working_set_bytes":
				return float64(c.memMi) * 1024 * 1024
			case "container_cpu_cfs_throttled_seconds_total":
				return float64(c.cpuMilli) / 1000 / 20
			case "container_network_receive_bytes_total":
				return float64(c.cpuMilli) * 300
			case "container_network_transmit_bytes_total":
				return float64(c.cpuMilli) * 120
			case "container_fs_reads_bytes_total":
				return float64(c.memMi) * 40
			default:
				return float64(c.memMi) * 90
			}
		}
		for _, use := range s.podUsage("") {
			for _, c := range use.containers {
				rows = append(rows, promRow{labels: podLabels(use.pod, c.name), value: of(c), wave: true})
			}
		}
		// The node's root cgroup (id="/"), as cAdvisor reports a whole machine.
		nodes, cpu, mem := s.nodeUsage()
		for i, node := range nodes {
			c := containerUse{cpuMilli: cpu[i], memMi: mem[i]}
			rows = append(rows, promRow{labels: map[string]string{"id": "/", "node": node, "instance": node + ":10250"}, value: of(c), wave: true})
		}
	case "kube_pod_container_resource_requests", "kube_pod_container_resource_limits":
		field := "requests"
		if name == "kube_pod_container_resource_limits" {
			field = "limits"
		}
		for _, o := range s.store {
			if o["kind"] != "Pod" || podPhase(o) == "Succeeded" || podPhase(o) == "Failed" {
				continue
			}
			for _, c := range listOf(o["spec"].(Object)["containers"]) {
				co, _ := c.(Object)
				res, _ := co["resources"].(Object)
				values, _ := res[field].(Object)
				cname, _ := co["name"].(string)
				for _, resource := range []string{"cpu", "memory"} {
					if q, ok := values[resource].(string); ok {
						labels := podLabels(o, cname)
						labels["resource"] = resource
						rows = append(rows, promRow{labels: labels, value: quantityValue(q)})
					}
				}
			}
		}
	case "kube_node_status_allocatable":
		for _, o := range s.store {
			if o["kind"] != "Node" {
				continue
			}
			node, _ := o["metadata"].(Object)["name"].(string)
			st, _ := o["status"].(Object)
			alloc, _ := st["allocatable"].(Object)
			for _, resource := range []string{"cpu", "memory", "pods"} {
				if q, ok := alloc[resource].(string); ok {
					rows = append(rows, promRow{labels: map[string]string{"node": node, "resource": resource}, value: quantityValue(q)})
				}
			}
		}
	case "kube_pod_info", "kube_pod_container_status_restarts_total":
		for _, o := range s.store {
			if o["kind"] != "Pod" {
				continue
			}
			if name == "kube_pod_info" {
				rows = append(rows, promRow{labels: podLabels(o, ""), value: 1})
				continue
			}
			st, _ := o["status"].(Object)
			for _, cs := range listOf(st["containerStatuses"]) {
				c, _ := cs.(Object)
				cname, _ := c["name"].(string)
				rows = append(rows, promRow{labels: podLabels(o, cname), value: float64(intOf(c["restartCount"]))})
			}
		}
	}
	return rows
}

// quantityValue reads a Kubernetes quantity (100m, 128Mi, 2Gi, 4, 1.5) as a number.
func quantityValue(q string) float64 {
	suffixes := []struct {
		s string
		f float64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"m", 0.001}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}}
	for _, sf := range suffixes {
		if strings.HasSuffix(q, sf.s) {
			v, _ := strconv.ParseFloat(strings.TrimSuffix(q, sf.s), 64)
			return v * sf.f
		}
	}
	v, _ := strconv.ParseFloat(q, 64)
	return v
}

// wave is the daily shape of a usage series at time t, different per series.
func wave(labels map[string]string, t float64) float64 {
	h := fnv.New32a()
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k + "=" + labels[k] + ","))
	}
	// One rhythm for the whole cluster (busy by day), each series a little early or late, so a
	// sum keeps the wave.
	phase := float64(h.Sum32()%1000) / 1000
	return 1 + 0.2*math.Sin(2*math.Pi*t/86400+phase)
}

type promSeries struct {
	metric map[string]string
	at     func(t float64) float64
}

// promEval answers one query at the shape described at the top of this file.
func (s *Server) promEval(q string, history time.Duration) []promSeries {
	q = strings.TrimSpace(q)
	if regexp.MustCompile(`^vector\(\s*1\s*\)$`).MatchString(q) {
		return []promSeries{{metric: map[string]string{}, at: func(float64) float64 { return 1 }}}
	}
	// "a or b or c": the first alternative with data, as Prometheus would return for disjoint ones.
	if parts := strings.Split(q, " or "); len(parts) > 1 {
		for _, part := range parts {
			if out := s.promEval(part, history); len(out) > 0 {
				return out
			}
		}
		return nil
	}
	name, matchers, ok := promSelector(q)
	if !ok {
		return nil
	}
	if strings.HasPrefix(q, "time()") && strings.Contains(q, "min_over_time(timestamp(") {
		seconds := history.Seconds()
		return []promSeries{{metric: map[string]string{}, at: func(float64) float64 { return seconds }}}
	}
	var rows []promRow
	for _, r := range s.promRows(name) {
		keep := true
		for _, m := range matchers {
			if !m.matches(r.labels) {
				keep = false
				break
			}
		}
		if keep {
			rows = append(rows, r)
		}
	}
	value := func(r promRow, t float64) float64 {
		if r.wave {
			return r.value * wave(r.labels, t)
		}
		return r.value
	}
	switch {
	case promByRE.MatchString(q):
		// "max by (namespace, pod, container) (..._over_time(...))": Rightsizing's 95th percentile of
		// CPU or peak of memory over the window, a fifth above now. Other "<op> by (labels)": one
		// series per group.
		m := promByRE.FindStringSubmatch(q)
		var by []string
		for _, l := range strings.Split(m[2], ",") {
			if l = strings.TrimSpace(l); l != "" {
				by = append(by, l)
			}
		}
		peak := strings.Contains(q, "_over_time(")
		groups := map[string][]promRow{}
		var order []string
		labelsOf := map[string]map[string]string{}
		for _, r := range rows {
			labels := map[string]string{}
			var key strings.Builder
			for _, l := range by {
				labels[l] = r.labels[l]
				key.WriteString(r.labels[l] + "\x00")
			}
			k := key.String()
			if _, seen := groups[k]; !seen {
				order = append(order, k)
				labelsOf[k] = labels
			}
			groups[k] = append(groups[k], r)
		}
		var out []promSeries
		for _, k := range order {
			members := groups[k]
			op := m[1]
			out = append(out, promSeries{metric: labelsOf[k], at: func(t float64) float64 {
				if op == "count" {
					return float64(len(members))
				}
				acc := 0.0
				for i, r := range members {
					v := value(r, t)
					if peak && r.wave {
						v = r.value * 1.2
					}
					switch {
					case i == 0 || op == "sum" || op == "avg":
						if i == 0 {
							acc = v
						} else {
							acc += v
						}
					case op == "max":
						acc = math.Max(acc, v)
					case op == "min":
						acc = math.Min(acc, v)
					}
				}
				if op == "avg" {
					acc /= float64(len(members))
				}
				return acc
			}})
		}
		return out
	case strings.HasPrefix(q, "count("):
		if len(rows) == 0 {
			return nil
		}
		n := float64(len(rows))
		return []promSeries{{metric: map[string]string{}, at: func(float64) float64 { return n }}}
	case strings.HasPrefix(q, "sum("):
		if len(rows) == 0 {
			return nil
		}
		return []promSeries{{metric: map[string]string{}, at: func(t float64) float64 {
			total := 0.0
			for _, r := range rows {
				total += value(r, t)
			}
			return total
		}}}
	}
	var out []promSeries
	for _, r := range rows {
		r := r
		out = append(out, promSeries{metric: r.labels, at: func(t float64) float64 { return value(r, t) }})
	}
	return out
}

// servePrometheus answers /api/v1/query and /api/v1/query_range through the service proxy.
func (s *Server) servePrometheus(w http.ResponseWriter, r *http.Request, endpoint string, history time.Duration) {
	_ = r.ParseForm()
	q := r.Form.Get("query")
	if strings.TrimSpace(q) == "" {
		send(w, 400, Object{"status": "error", "errorType": "bad_data", "error": "invalid parameter \"query\": unknown position: parse error: no expression found in input"})
		return
	}
	num := func(key string, fallback float64) float64 {
		if v, err := strconv.ParseFloat(r.Form.Get(key), 64); err == nil {
			return v
		}
		return fallback
	}
	now := float64(time.Now().Unix())
	s.mu.Lock()
	series := s.promEval(q, history)
	// Evaluate now, under the lock: the closures read rows built from the store.
	var results []any
	if endpoint == "query" {
		t := num("time", now)
		for _, ps := range series {
			results = append(results, Object{"metric": stringMap(ps.metric), "value": []any{t, formatSample(ps.at(t))}})
		}
	} else {
		start, end, step := num("start", now-3600), num("end", now), num("step", 60)
		if step <= 0 || end < start || (end-start)/step > 11000 {
			s.mu.Unlock()
			send(w, 400, Object{"status": "error", "errorType": "bad_data", "error": "exceeded maximum resolution of 11,000 points per timeseries. Try decreasing the query resolution (?step=XX)"})
			return
		}
		oldest := now - history.Seconds()
		for _, ps := range series {
			var values []any
			for t := start; t <= end; t += step {
				if t < oldest {
					continue
				}
				values = append(values, []any{t, formatSample(ps.at(t))})
			}
			if len(values) > 0 {
				results = append(results, Object{"metric": stringMap(ps.metric), "values": values})
			}
		}
	}
	s.mu.Unlock()
	if results == nil {
		results = []any{}
	}
	resultType := "vector"
	if endpoint == "query_range" {
		resultType = "matrix"
	}
	send(w, 200, Object{"status": "success", "data": Object{"resultType": resultType, "result": results}})
}

func stringMap(m map[string]string) Object {
	out := Object{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// formatSample writes a sample value the way Prometheus does: a string.
func formatSample(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
