package livetest

import (
	"math"
	"net/url"
	"strconv"
	"testing"
	"time"
)

const promBase = "/api/v1/namespaces/monitoring/services/http:prometheus-operated:9090/proxy/api/v1/"

func promServer(t *testing.T, history time.Duration) *Server {
	t.Helper()
	s := New()
	t.Cleanup(s.Close)
	s.SetPageSize(500)
	SeedPods(s, 40, 4)
	SeedCluster(s, time.Now())
	SeedPrometheus(s, time.Now(), history)
	return s
}

func promQuery(t *testing.T, s *Server, endpoint string, params url.Values) []any {
	t.Helper()
	code, body := do(t, s, "GET", promBase+endpoint+"?"+params.Encode(), "", "")
	if code != 200 || body["status"] != "success" {
		t.Fatalf("%s %v = %d %v", endpoint, params, code, body)
	}
	return body["data"].(Object)["result"].([]any)
}

func sampleOf(t *testing.T, r any) float64 {
	t.Helper()
	pair := r.(Object)["value"].([]any)
	v, err := strconv.ParseFloat(pair[1].(string), 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPrometheusIsFoundAsRubbanLooksForIt(t *testing.T) {
	s := promServer(t, 0)
	_, svc := do(t, s, "GET", "/api/v1/namespaces/monitoring/services/prometheus-operated", "", "")
	port := svc["spec"].(Object)["ports"].([]any)[0].(Object)
	if port["name"] != "web" || port["port"] != float64(9090) {
		t.Fatalf("service port = %v", port)
	}
	// The probe Rubban sends to every candidate, through each spelling of the service proxy.
	for _, base := range []string{promBase, "/api/v1/namespaces/monitoring/services/prometheus-operated:9090/proxy/api/v1/", "/api/v1/namespaces/monitoring/services/prometheus-operated:web/proxy/api/v1/"} {
		code, body := do(t, s, "GET", base+"query?query=vector(1)", "", "")
		if code != 200 || body["status"] != "success" {
			t.Fatalf("%s vector(1) = %d %v", base, code, body)
		}
	}
	// Without SeedPrometheus the proxy path is not served.
	plain := New()
	t.Cleanup(plain.Close)
	if code, _ := do(t, plain, "GET", promBase+"query?query=vector(1)", "", ""); code == 200 {
		t.Fatal("a server without -prometheus answered a Prometheus query")
	}
}

func TestPrometheusUsageAgreesWithMetricsServer(t *testing.T) {
	s := promServer(t, 0)
	_, list := do(t, s, "GET", "/apis/metrics.k8s.io/v1beta1/namespaces/ns-01/pods", "", "")
	pm := list["items"].([]any)[0].(Object)
	pod := pm["metadata"].(Object)["name"].(string)
	c := pm["containers"].([]any)[0].(Object)
	cpuMilli, _ := strconv.Atoi(c["usage"].(Object)["cpu"].(string)[:len(c["usage"].(Object)["cpu"].(string))-1])
	q := `sum(rate(container_cpu_usage_seconds_total{namespace="ns-01",pod=~"` + pod + `",container="` + c["name"].(string) + `"}[5m]))`
	result := promQuery(t, s, "query", url.Values{"query": {q}})
	if len(result) != 1 {
		t.Fatalf("%d series, want 1", len(result))
	}
	got, want := sampleOf(t, result[0]), float64(cpuMilli)/1000
	if got < want*0.79 || got > want*1.21 { // the daily wave: a fifth up or down
		t.Fatalf("cpu = %v, metrics-server says %v", got, want)
	}
	// A matcher that matches nothing gives no series, as Prometheus does.
	if r := promQuery(t, s, "query", url.Values{"query": {`sum(container_memory_working_set_bytes{namespace="nowhere"})`}}); len(r) != 0 {
		t.Fatalf("nowhere = %v", r)
	}
	// A series the fake does not keep: empty, not an error.
	if r := promQuery(t, s, "query", url.Values{"query": {`sum(rate(nginx_ingress_controller_requests[5m]))`}}); len(r) != 0 {
		t.Fatalf("nginx = %v", r)
	}
}

func TestPrometheusAnswersRightsizingQueries(t *testing.T) {
	s := promServer(t, 72*time.Hour)
	sel := `container!="",container!="POD",namespace="ns-02"`
	cpu := promQuery(t, s, "query", url.Values{"query": {`max by (namespace, pod, container) (quantile_over_time(0.95, rate(container_cpu_usage_seconds_total{` + sel + `}[5m])[7d:5m]))`}})
	if len(cpu) == 0 {
		t.Fatal("no cpu rows")
	}
	for _, r := range cpu {
		m := r.(Object)["metric"].(Object)
		if m["namespace"] != "ns-02" || m["pod"] == "" || m["container"] == "" || m["container"] == "POD" || len(m) != 3 {
			t.Fatalf("row labels = %v", m)
		}
	}
	coverage := promQuery(t, s, "query", url.Values{"query": {`time() - min_over_time(timestamp(count(container_memory_working_set_bytes{` + sel + `}))[7d:1h])`}})
	if len(coverage) != 1 || sampleOf(t, coverage[0]) != 72*3600 {
		t.Fatalf("coverage = %v, want 3 days", coverage)
	}
}

func TestPrometheusRangeFollowsTheWaveAndStopsAtItsHistory(t *testing.T) {
	s := promServer(t, 24*time.Hour)
	now := time.Now().Unix()
	q := url.Values{"query": {`sum(container_memory_working_set_bytes{id="/"})`}, "start": {strconv.FormatInt(now-2*86400, 10)}, "end": {strconv.FormatInt(now, 10)}, "step": {"3600"}}
	result := promQuery(t, s, "query_range", q)
	if len(result) != 1 {
		t.Fatalf("%d series", len(result))
	}
	values := result[0].(Object)["values"].([]any)
	if len(values) < 23 || len(values) > 25 { // one day of hourly points, not two
		t.Fatalf("%d points for 48 h with 24 h of history", len(values))
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, v := range values {
		f, _ := strconv.ParseFloat(v.([]any)[1].(string), 64)
		lo, hi = math.Min(lo, f), math.Max(hi, f)
	}
	if hi <= lo*1.05 {
		t.Fatalf("flat line %v..%v", lo, hi)
	}
	// Requests and allocatable come from the specs and do not move.
	req := promQuery(t, s, "query", url.Values{"query": {`sum(kube_pod_container_resource_requests{resource="cpu",namespace="ns-01"})`}})
	if got := sampleOf(t, req[0]); math.Abs(got-10*0.2) > 1e-9 { // 10 pods, two 100m containers each
		t.Fatalf("cpu requests ns-01 = %v", got)
	}
	if code, body := do(t, s, "GET", promBase+"query?query=", "", ""); code != 400 || body["errorType"] != "bad_data" {
		t.Fatalf("empty query = %d %v", code, body)
	}
}

// The Metrics tab of a Deployment asks for its pods by a pattern with a length in braces.
func TestPrometheusReadsAPatternWithBraces(t *testing.T) {
	s := promServer(t, 0)
	sum := func(pattern string) float64 {
		t.Helper()
		result := promQuery(t, s, "query", url.Values{"query": {`sum(container_memory_working_set_bytes{namespace="ns-00",pod=~"` + pattern + `",container!=""})`}})
		if len(result) == 0 {
			return 0
		}
		return sampleOf(t, result[0])
	}
	if own, all := sum("app-0-[4-9bcdf]{5,10}-[a-z0-9]{5}"), sum("app-0-.*"); own == 0 || own != all {
		t.Fatalf("by its pattern %v, by its name %v", own, all)
	}
	if none := sum("app-0-[0-3]{5,10}-[a-z0-9]{5}"); none != 0 {
		t.Fatalf("a pattern that matches no pod gives %v", none)
	}
}

func TestPrometheusGroupsBy(t *testing.T) {
	s := promServer(t, 0)
	result := promQuery(t, s, "query", url.Values{"query": {`sum by (namespace) (rate(container_cpu_usage_seconds_total{container!=""}[5m]))`}})
	seen := map[string]bool{}
	for _, r := range result {
		m := r.(Object)["metric"].(Object)
		if len(m) != 1 || seen[m["namespace"].(string)] {
			t.Fatalf("group labels = %v", m)
		}
		seen[m["namespace"].(string)] = true
	}
	if !seen["ns-00"] || !seen["monitoring"] || len(seen) != 5 { // ns-00..ns-03 and monitoring
		t.Fatalf("groups = %v", seen)
	}
	pods := promQuery(t, s, "query", url.Values{"query": {`count(kube_pod_info{namespace="ns-01"})`}})
	if sampleOf(t, pods[0]) != 10 {
		t.Fatalf("pods in ns-01 = %v", pods)
	}
}
