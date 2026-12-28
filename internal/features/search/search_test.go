package search

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
	"github.com/HosHaggag/rubban/internal/tlsinfo/tlsinfotest"

	"github.com/HosHaggag/rubban/internal/kobj"
)

func TestMatchRankPrefersPrefixThenWordStartThenSubstring(t *testing.T) {
	for _, c := range []struct {
		text, needle string
		want         int
	}{
		{"payments-api", "pay", 0}, {"checkout-payments", "pay", 1}, {"my.payments", "pay", 1},
		{"prepayments", "pay", 2}, {"api", "pay", -1}, {"paypal-payments", "pay", 0},
		{"xxpay-pay", "pay", 1}, {"", "pay", -1},
	} {
		if got := matchRank(c.text, c.needle); got != c.want {
			t.Errorf("matchRank(%q,%q) = %d, want %d", c.text, c.needle, got, c.want)
		}
	}
}

func TestSearchEntriesRankLimitAndTruncate(t *testing.T) {
	pods := []searchEntry{
		{Resource: "pods", Kind: "Pod", Namespace: "a", Name: "prepayments-1"},
		{Resource: "pods", Kind: "Pod", Namespace: "a", Name: "checkout-payments-7d9"},
		{Resource: "pods", Kind: "Pod", Namespace: "a", Name: "payments-api-5f6d8-abcde"},
		{Resource: "pods", Kind: "Pod", Namespace: "b", Name: "unrelated"},
	}
	services := []searchEntry{
		{Resource: "services", Kind: "Service", Namespace: "a", Name: "payments"},
		{Resource: "services", Kind: "Service", Namespace: "a", Name: "gateway", App: "payments-gateway"},
	}
	got, truncated := searchEntries([][]searchEntry{pods, services}, "  Pay ", 10)
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
	}
	// Prefix by name (shorter first), then the label prefix (loses to names), word start, substring.
	want := []string{"payments", "payments-api-5f6d8-abcde", "gateway", "checkout-payments-7d9", "prepayments-1"}
	if !reflect.DeepEqual(names, want) || truncated {
		t.Fatalf("%v truncated=%v", names, truncated)
	}
	got, truncated = searchEntries([][]searchEntry{pods, services}, "pay", 2)
	if len(got) != 2 || !truncated || got[0].Name != "payments" {
		t.Fatalf("limit: %v %v", got, truncated)
	}
	if got, truncated := searchEntries([][]searchEntry{pods}, "zzz", 5); len(got) != 0 || truncated {
		t.Fatal("no match")
	}
	// Equal quality and length: kind order, then name.
	tie, _ := searchEntries([][]searchEntry{{{Resource: "pods", Name: "abc"}}, {{Resource: "services", Name: "abd"}}, {{Resource: "x", Name: "abb"}}}, "ab", 5)
	if tie[0].Resource != "pods" || tie[1].Resource != "services" || tie[2].Resource != "x" {
		t.Fatalf("%v", tie)
	}
}

func TestSearchStatusText(t *testing.T) {
	cases := []struct {
		resource string
		item     kobj.Obj
		want     string
	}{
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Running", "containerStatuses": []any{kobj.Obj{"ready": true}, kobj.Obj{"ready": false}}}}, "Running 1/2"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Pending"}}, "Pending"},
		// U-004: the word of the Pods list's Status column, not the phase, with the ready count.
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Running", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"waiting": kobj.Obj{"reason": "CrashLoopBackOff", "message": "back-off 5m0s restarting failed container=app"}}, "lastState": kobj.Obj{"terminated": kobj.Obj{"reason": "OOMKilled", "exitCode": 137.0}}}}}}, "CrashLoopBackOff 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Pending", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"waiting": kobj.Obj{"reason": "ImagePullBackOff"}}}}}}, "ImagePullBackOff 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Pending", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"waiting": kobj.Obj{"reason": "ContainerCreating"}}}}}}, "Pending 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Running", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"terminated": kobj.Obj{"reason": "Error", "exitCode": 1.0}}}}}}, "Error 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Succeeded", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"terminated": kobj.Obj{"reason": "Completed", "exitCode": 0.0}}}}}}, "Succeeded 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Pending", "initContainerStatuses": []any{kobj.Obj{"state": kobj.Obj{"waiting": kobj.Obj{"reason": "CreateContainerConfigError"}}}}, "containerStatuses": []any{kobj.Obj{"ready": false}}}}, "CreateContainerConfigError 0/1"},
		{"pods", kobj.Obj{"metadata": kobj.Obj{"deletionTimestamp": "2026-12-15T00:00:00Z"}, "status": kobj.Obj{"phase": "Running", "containerStatuses": []any{kobj.Obj{"ready": true}}}}, "Terminating 1/1"},
		// D-011: the live layer decodes numbers as json.Number; a finished init container (exit 0) is not a failure.
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Running", "initContainerStatuses": []any{kobj.Obj{"ready": true, "state": kobj.Obj{"terminated": kobj.Obj{"reason": "Completed", "exitCode": json.Number("0")}}}}, "containerStatuses": []any{kobj.Obj{"ready": true, "state": kobj.Obj{"running": kobj.Obj{}}}}}}, "Running 1/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Succeeded", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"terminated": kobj.Obj{"reason": "Completed", "exitCode": json.Number("0")}}}}}}, "Succeeded 0/1"},
		{"pods", kobj.Obj{"status": kobj.Obj{"phase": "Running", "containerStatuses": []any{kobj.Obj{"ready": false, "state": kobj.Obj{"terminated": kobj.Obj{"reason": "Error", "exitCode": json.Number("2")}}}}}}, "Error 0/1"},
		{"deployments", kobj.Obj{"spec": kobj.Obj{"replicas": 3.0}, "status": kobj.Obj{"readyReplicas": 2.0}}, "2/3 ready"},
		{"deployments", kobj.Obj{"status": kobj.Obj{}}, "0/1 ready"},
		{"daemonsets", kobj.Obj{"status": kobj.Obj{"numberReady": 4.0, "desiredNumberScheduled": 5.0}}, "4/5 ready"},
		{"jobs", kobj.Obj{"status": kobj.Obj{"conditions": []any{kobj.Obj{"type": "Complete", "status": "True"}}}}, "Complete"},
		{"nodes", kobj.Obj{"status": kobj.Obj{"conditions": []any{kobj.Obj{"type": "Ready", "status": "False"}}}}, "NotReady"},
		{"persistentvolumeclaims", kobj.Obj{"status": kobj.Obj{"phase": "Bound"}}, "Bound"},
		{"applications.argoproj.io", kobj.Obj{"status": kobj.Obj{"sync": kobj.Obj{"status": "OutOfSync"}, "health": kobj.Obj{"status": "Degraded"}}}, "Degraded OutOfSync"},
		{"services", kobj.Obj{}, ""},
	}
	for _, c := range cases {
		if got := searchStatus(c.resource, c.item); got != c.want {
			t.Errorf("%s: %q, want %q", c.resource, got, c.want)
		}
	}
}

// searchHandler serves `kubectl get <resource> --all-namespaces` from fixtures and counts the lists.
type searchHandler struct {
	mu    sync.Mutex
	lists map[string]int
	items map[string][]any
	argo  bool
	fail  map[string]string
}

func (h *searchHandler) handle(args []string, _ server.RunOptions) server.Result {
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "--raw="):
		if r, ok := servertest.DiscoveryAnswer(args, h.argo); ok {
			return r
		}
	case len(args) > 2 && args[0] == "get":
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.lists == nil {
			h.lists = map[string]int{}
		}
		h.lists[args[1]]++
		if msg := h.fail[args[1]]; msg != "" {
			return server.Result{Stderr: msg, Code: 1}
		}
		return servertest.Out(map[string]any{"items": h.items[args[1]]}, 0)
	}
	return server.Result{Stderr: "unexpected " + joined, Code: 1}
}

func (h *searchHandler) count(resource string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lists[resource]
}

func item(name, namespace string, labels map[string]any, extra map[string]any) map[string]any {
	meta := map[string]any{"name": name}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	if labels != nil {
		meta["labels"] = labels
	}
	m := map[string]any{"metadata": meta}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func searchFixture(t *testing.T, h *searchHandler) *servertest.Fixture {
	t.Helper()
	if h.items == nil {
		h.items = map[string][]any{
			"pods":        {item("payments-api-1", "shop", map[string]any{"app": "payments"}, map[string]any{"status": map[string]any{"phase": "Running"}}), item("web-1", "shop", nil, nil)},
			"deployments": {item("payments-api", "shop", nil, map[string]any{"spec": map[string]any{"replicas": 2.0}, "status": map[string]any{"readyReplicas": 2.0}}), item("checkout", "shop", map[string]any{"app.kubernetes.io/name": "payments-checkout"}, nil)},
			"services":    {item("payments", "shop", nil, nil)},
			"namespaces":  {item("payments-staging", "", nil, map[string]any{"status": map[string]any{"phase": "Active"}})},
			"secrets":     {item("payments-db-password", "shop", nil, map[string]any{"data": map[string]any{"password": "c3VwZXItc2VjcmV0"}, "stringData": map[string]any{"x": "hunter2"}})},
		}
	}
	return servertest.NewArgs(t, h.handle)
}

func results(t *testing.T, res servertest.Response) []map[string]any {
	t.Helper()
	if res.Status != 200 {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	var out []map[string]any
	for _, r := range res.Value["results"].([]any) {
		out = append(out, r.(map[string]any))
	}
	return out
}

func TestSearchFindsAndRanksAcrossKinds(t *testing.T) {
	h := &searchHandler{}
	f := searchFixture(t, h)
	got := results(t, f.Get("/api/search?context=dev&q=payments"))
	var order []string
	for _, r := range got {
		order = append(order, fmt.Sprintf("%s/%s", r["kind"], r["name"]))
	}
	want := []string{"Service/payments", "Deployment/payments-api", "Pod/payments-api-1", "Namespace/payments-staging", "Secret/payments-db-password", "Deployment/checkout"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order %v", order)
	}
	pod := got[2]
	if pod["resource"] != "pods" || pod["namespace"] != "shop" || pod["app"] != "payments" || pod["status"] != "Running" {
		t.Fatalf("pod %v", pod)
	}
	if got[1]["status"] != "2/2 ready" || got[3]["namespace"] != nil || got[5]["app"] != "payments-checkout" {
		t.Fatalf("%v %v", got[1], got[3])
	}
	for _, r := range []string{"pods", "secrets", "nodes", "namespaces"} {
		if h.count(r) != 1 {
			t.Errorf("%s listed %d times", r, h.count(r))
		}
	}
}

func TestSearchNeverReturnsSecretValues(t *testing.T) {
	f := searchFixture(t, &searchHandler{})
	res := f.Get("/api/search?context=dev&q=password")
	got := results(t, res)
	if len(got) != 1 || got[0]["kind"] != "Secret" || got[0]["name"] != "payments-db-password" {
		t.Fatalf("%v", got)
	}
	for _, leak := range []string{"c3VwZXItc2VjcmV0", "hunter2", "stringData", `"data"`} {
		if strings.Contains(string(res.Raw), leak) {
			t.Fatalf("servertest.Response contains %q: %s", leak, res.Raw)
		}
	}
}

func TestSearchLimitAndTruncation(t *testing.T) {
	var pods []any
	for i := 0; i < 30; i++ {
		pods = append(pods, item(fmt.Sprintf("worker-%02d", i), "jobs", nil, nil))
	}
	f := searchFixture(t, &searchHandler{items: map[string][]any{"pods": pods}})
	res := f.Get("/api/search?context=dev&q=worker&limit=5")
	if got := results(t, res); len(got) != 5 || res.Value["truncated"] != true || got[0]["name"] != "worker-00" {
		t.Fatalf("%v %v", got, res.Value["truncated"])
	}
	res = f.Get("/api/search?context=dev&q=worker")
	if len(results(t, res)) != searchDefault || res.Value["truncated"] != true {
		t.Fatal("default limit")
	}
	res = f.Get("/api/search?context=dev&q=worker-0&limit=50")
	if len(results(t, res)) != 10 || res.Value["truncated"] != false {
		t.Fatalf("%v", res.Value["truncated"])
	}
}

func TestSearchIncludesArgoApplicationsOnlyWhenDiscovered(t *testing.T) {
	apps := []any{item("payments-app", "argocd", nil, map[string]any{"status": map[string]any{"health": map[string]any{"status": "Healthy"}, "sync": map[string]any{"status": "Synced"}}})}
	without := &searchHandler{items: map[string][]any{"applications.argoproj.io": apps}}
	f := searchFixture(t, without)
	if got := results(t, f.Get("/api/search?context=dev&q=payments")); len(got) != 0 || without.count("applications.argoproj.io") != 0 {
		t.Fatalf("%v", got)
	}
	with := &searchHandler{argo: true, items: map[string][]any{"applications.argoproj.io": apps}}
	g := searchFixture(t, with)
	got := results(t, g.Get("/api/search?context=dev&q=payments"))
	if len(got) != 1 || got[0]["kind"] != "Application" || got[0]["resource"] != "applications.argoproj.io" || got[0]["status"] != "Healthy Synced" {
		t.Fatalf("%v", got)
	}
}

func TestSearchSkipsKindsItCannotListButReportsTotalFailure(t *testing.T) {
	h := &searchHandler{fail: map[string]string{"secrets": `secrets is forbidden: User "x" cannot list`, "nodes": "forbidden"}}
	f := searchFixture(t, h)
	if got := results(t, f.Get("/api/search?context=dev&q=payments")); len(got) < 3 {
		t.Fatalf("%v", got)
	}
	all := map[string]string{}
	for _, k := range searchKinds {
		all[k.resource] = "Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1"
	}
	g := searchFixture(t, &searchHandler{fail: all})
	res := g.Get("/api/search?context=dev&q=payments")
	if res.Status != 502 || res.Value["code"] != "credentials" {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
}

// During an incident the API server may refuse one list (503, 429, a timeout). "No such pod" would then
// be wrong, so the answer names the kinds it could not read; kinds the identity may not list, or that
// the cluster does not have, stay out without a word.
func TestSearchNamesTheKindsItCouldNotRead(t *testing.T) {
	h := &searchHandler{fail: map[string]string{
		"pods":      "Error from server (ServiceUnavailable): the server is currently unable to handle the request",
		"secrets":   `Error from server (Forbidden): secrets is forbidden: User "x" cannot list resource "secrets" in API group "" at the cluster scope`,
		"ingresses": `error: the server doesn't have a resource type "ingresses"`,
	}}
	f := searchFixture(t, h)
	res := f.Get("/api/search?context=dev&q=payments-api-1")
	if got := results(t, res); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	failed, _ := res.Value["failed"].([]any)
	if len(failed) != 1 {
		t.Fatalf("failed %v", res.Value["failed"])
	}
	if pods := failed[0].(map[string]any); pods["resource"] != "pods" || !strings.Contains(pods["error"].(string), "currently unable to handle the request") {
		t.Fatalf("failed %v", pods)
	}
	delete(h.fail, "pods")
	res = f.Get("/api/search?context=dev&q=payments-api-1")
	if got := results(t, res); len(got) != 1 || len(res.Value["failed"].([]any)) != 0 {
		t.Fatalf("a failed list is not remembered: %s", res.Raw)
	}
}

func TestSearchIndexIsKeptForTwentySecondsPerContext(t *testing.T) {
	h := &searchHandler{}
	f := searchFixture(t, h)
	now := time.Now()
	searchNow = func() time.Time { return now }
	t.Cleanup(func() { searchNow = time.Now })
	f.Get("/api/search?context=dev&q=payments")
	f.Get("/api/search?context=dev&q=pay")
	if h.count("pods") != 1 {
		t.Fatalf("keystrokes must not relist: %d", h.count("pods"))
	}
	f.Get("/api/search?context=prod&q=pay")
	if h.count("pods") != 2 {
		t.Fatal("another context is another index")
	}
	now = now.Add(21 * time.Second)
	f.Get("/api/search?context=dev&q=pay")
	if h.count("pods") != 3 {
		t.Fatal("an old index is rebuilt")
	}
}

func TestSearchValidatesItsInput(t *testing.T) {
	h := &searchHandler{}
	f := searchFixture(t, h)
	for name, route := range map[string]string{
		"no context": "/api/search?q=payments",
		"no query":   "/api/search?context=dev",
		"one letter": "/api/search?context=dev&q=p",
		"blank":      "/api/search?context=dev&q=%20%20%20",
		"too long":   "/api/search?context=dev&q=" + strings.Repeat("a", 65),
		"limit 0":    "/api/search?context=dev&q=pay&limit=0",
		"limit 51":   "/api/search?context=dev&q=pay&limit=51",
		"limit text": "/api/search?context=dev&q=pay&limit=ten",
		"control":    "/api/search?context=dev&q=pa%00y",
	} {
		if res := f.Get(route); res.Status != 400 {
			t.Errorf("%s: %d", name, res.Status)
		}
	}
	if len(f.Commands()) != 0 {
		t.Fatal("nothing may run for invalid input")
	}
}

func TestSearchNeverReturnsTLSSecretValues(t *testing.T) {
	tls := tlsinfotest.New(t, "shop", "shop-tls", []string{"shop.example.com"}, time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC))
	f := searchFixture(t, &searchHandler{items: map[string][]any{"secrets": {tls.Object}}})
	res := f.Get("/api/search?context=dev&q=shop-tls")
	if got := results(t, res); len(got) != 1 || got[0]["name"] != "shop-tls" {
		t.Fatalf("%v", got)
	}
	for _, leak := range tls.Forbidden {
		if strings.Contains(string(res.Raw), leak) {
			t.Fatalf("search leaks %q: %s", leak, res.Raw)
		}
	}
}

func TestSearchFindsPodsNodesAndServicesByAddressAndWorkloadsByImage(t *testing.T) {
	podSpec := func(ip, image string) map[string]any {
		return map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": image}}}, "status": map[string]any{"phase": "Running", "podIP": ip, "podIPs": []any{map[string]any{"ip": ip}}}}
	}
	h := &searchHandler{items: map[string][]any{
		"pods":        {item("payments-api-7d4b9c-x2k9p", "shop", nil, podSpec("10.4.2.17", "registry.example.com/team/payments:4.3.0")), item("web-10-4-2-17", "shop", nil, podSpec("10.9.9.9", "nginx:1.27"))},
		"deployments": {item("checkout", "shop", nil, map[string]any{"spec": map[string]any{"replicas": 1.0, "template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "registry.example.com/team/payments:4.3.0"}}}}}})},
		"cronjobs":    {item("nightly", "shop", nil, map[string]any{"spec": map[string]any{"jobTemplate": map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "job", "image": "registry.example.com/team/payments:4.3.0"}}}}}}}})},
		"services":    {item("payments", "shop", nil, map[string]any{"spec": map[string]any{"clusterIP": "10.96.0.42", "clusterIPs": []any{"10.96.0.42"}}})},
		"nodes":       {item("node-1", "", nil, map[string]any{"status": map[string]any{"addresses": []any{map[string]any{"type": "InternalIP", "address": "10.0.1.5"}, map[string]any{"type": "Hostname", "address": "node-1.internal"}}}})},
		"secrets":     {item("tls", "shop", nil, map[string]any{"data": map[string]any{"ip": "MTAuNC4yLjE3"}, "metadata": map[string]any{"name": "tls", "namespace": "shop", "annotations": map[string]any{"ip": "10.4.2.17"}}})},
	}}
	f := searchFixture(t, h)
	byIP := results(t, f.Get("/api/search?context=dev&q=10.4.2.17"))
	if len(byIP) != 1 || byIP[0]["name"] != "payments-api-7d4b9c-x2k9p" || byIP[0]["matched"] != "IP 10.4.2.17" {
		t.Fatalf("by pod IP %v", byIP)
	}
	if got := results(t, f.Get("/api/search?context=dev&q=10.96.0.42")); len(got) != 1 || got[0]["kind"] != "Service" || got[0]["matched"] != "IP 10.96.0.42" {
		t.Fatalf("by cluster IP %v", got)
	}
	if got := results(t, f.Get("/api/search?context=dev&q=10.0.1.5")); len(got) != 1 || got[0]["kind"] != "Node" {
		t.Fatalf("by node address %v", got)
	}
	byImage := results(t, f.Get("/api/search?context=dev&q=payments:4.3"))
	names := []string{}
	for _, r := range byImage {
		names = append(names, fmt.Sprint(r["kind"], "/", r["name"], " ", r["matched"]))
	}
	// Same rank: shorter names first, as for name matches.
	want := []string{"CronJob/nightly image …/team/payments:4.3.0", "Deployment/checkout image …/team/payments:4.3.0", "Pod/payments-api-7d4b9c-x2k9p image …/team/payments:4.3.0"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("by image %v", names)
	}
	// A name match ranks above an address match, and Secrets are found by name only.
	mixed := results(t, f.Get("/api/search?context=dev&q=payments"))
	if mixed[0]["name"] != "payments" || mixed[0]["matched"] != nil {
		t.Fatalf("name first %v", mixed)
	}
	if got := results(t, f.Get("/api/search?context=dev&q=10.4.2")); len(got) != 1 || got[0]["name"] != "payments-api-7d4b9c-x2k9p" {
		t.Fatalf("an address prefix finds the pod, the secret's annotation does not count: %v", got)
	}
}
