package accesscheck

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"

	"github.com/HosHaggag/rubban/internal/kobj"
)

func TestAccessChecksHaveUniqueIDsAndNeedARealVerb(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range accessChecks {
		if seen[c.ID] {
			t.Errorf("duplicate id %q", c.ID)
		}
		seen[c.ID] = true
		if c.Feature == "" || c.Resource == "" || !slices.Contains([]string{"get", "list", "watch", "create", "update", "patch", "delete"}, c.Verb) || !slices.Contains([]string{"namespace", "cluster"}, c.Scope) {
			t.Errorf("incomplete check %+v", c)
		}
		if c.Argo && c.Namespace != "argocd" {
			t.Errorf("%s: Argo CD checks look in the argocd namespace", c.ID)
		}
		if c.AddonHome && c.Addon == "" {
			t.Errorf("%s: the home of which add-on?", c.ID)
		}
	}
	for _, id := range []string{"logs", "exec", "attach", "port-forward", "secrets", "edit", "scale", "delete", "node-shell", "helm", "crds", "prometheus", "kubelet-summary",
		"addons-find-workloads", "addons-find-services", "seaweedfs-health", "addon-action-cert-manager", "addon-action-external-secrets", "addon-action-flux", "addon-action-keda"} {
		if !seen[id] {
			t.Errorf("README §6 lists %q but no check covers it", id)
		}
	}
}

func TestAccessCheckResolvesNamespaces(t *testing.T) {
	byID := map[string]accessCheck{}
	for _, c := range accessChecks {
		byID[c.ID] = c.resolved("apps", "observability", map[string][]string{"seaweedfs": {"files", "files-test"}, "cert-manager": {"cert-manager"}})
	}
	// SeaweedFS' health is read where it runs; a Certificate is renewed where the user's own are.
	want := map[string]string{"logs": "apps", "browse-list-nodes": "", "node-shell": "kube-system", "prometheus": "observability", "argo-get": "argocd", "helm": "apps", "crds": "",
		"addons-find-services": "", "seaweedfs-health": "files", "addon-action-cert-manager": "apps"}
	for id, ns := range want {
		if byID[id].Namespace != ns {
			t.Errorf("%s: namespace %q, want %q", id, byID[id].Namespace, ns)
		}
	}
}

// canIHandler answers `auth can-i` from a deny list and serves discovery with or without Argo CD.
type canIHandler struct {
	mu     sync.Mutex
	calls  [][]string
	deny   []string // "verb resource" prefixes that answer no
	argo   bool
	whoami string
}

func (h *canIHandler) handle(args []string, _ server.RunOptions) server.Result {
	h.mu.Lock()
	h.calls = append(h.calls, args)
	h.mu.Unlock()
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "auth can-i"):
		rest := strings.SplitN(joined, "auth can-i ", 2)[1]
		for _, d := range h.deny {
			if strings.HasPrefix(rest, d) {
				return server.Result{Stdout: "no\n", Code: 1}
			}
		}
		return server.Result{Stdout: "yes\n"}
	case strings.Contains(joined, "auth whoami"):
		if h.whoami == "" {
			return server.Result{Stderr: "unknown command", Code: 1}
		}
		return servertest.Out(map[string]any{"status": map[string]any{"userInfo": map[string]any{"username": h.whoami, "groups": []any{"system:authenticated"}}}}, 0)
	case strings.Contains(joined, "--raw="):
		if r, ok := servertest.DiscoveryAnswer(args, h.argo); ok {
			return r
		}
	}
	return server.Result{Stderr: "unexpected " + joined, Code: 1}
}

func (h *canIHandler) canICalls() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]string
	for _, c := range h.calls {
		if slices.Contains(c, "can-i") {
			out = append(out, c)
		}
	}
	return out
}

func checkByID(t *testing.T, res servertest.Response) map[string]map[string]any {
	t.Helper()
	if res.Status != 200 {
		t.Fatalf("status %d %v", res.Status, res.Value)
	}
	out := map[string]map[string]any{}
	for _, c := range res.Value["checks"].([]any) {
		m := c.(map[string]any)
		out[m["id"].(string)] = m
	}
	return out
}

func TestAccessCheckThroughKubectl(t *testing.T) {
	h := &canIHandler{deny: []string{"patch ", "delete ", "get secrets"}, whoami: "alice@example.com"}
	f := servertest.NewArgs(t, h.handle)
	res := f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "apps"})
	checks := checkByID(t, res)
	if res.Value["user"] != "alice@example.com" || !sameJSON(res.Value["groups"], []any{"system:authenticated"}) {
		t.Fatalf("identity %v", res.Value)
	}
	for id, allowed := range map[string]bool{"browse-list-pods": true, "logs": true, "exec": true, "edit": false, "scale": false, "delete": false, "secrets": false, "helm": true, "node-shell": true} {
		if checks[id]["allowed"] != allowed {
			t.Errorf("%s: allowed=%v", id, checks[id]["allowed"])
		}
	}
	if _, ok := checks["argo-get"]; ok {
		t.Fatal("Argo CD checks must be skipped when the group is absent")
	}
	want := map[string][]string{
		"logs":              {"--context=dev", "auth", "can-i", "get", "pods", "--subresource=log", "--namespace=apps"},
		"browse-list-nodes": {"--context=dev", "auth", "can-i", "list", "nodes"},
		"metrics-pods":      {"--context=dev", "auth", "can-i", "list", "pods.metrics.k8s.io", "--namespace=apps"},
		"node-shell":        {"--context=dev", "auth", "can-i", "create", "pods", "--namespace=kube-system"},
		"prometheus":        {"--context=dev", "auth", "can-i", "get", "services", "--subresource=proxy", "--namespace=monitoring"},
	}
	calls := h.canICalls()
	for id, args := range want {
		if !slices.ContainsFunc(calls, func(c []string) bool { return slices.Equal(c, args) }) {
			t.Errorf("%s: no call %q among %d", id, args, len(calls))
		}
	}
	for _, c := range calls {
		if slices.Contains(c, "--all-namespaces") {
			t.Errorf("a namespace was given, got %q", c)
		}
	}
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestAccessCheckAllNamespacesAndArgoCD(t *testing.T) {
	h := &canIHandler{argo: true}
	f := servertest.NewArgs(t, h.handle)
	checks := checkByID(t, f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "*"}))
	for _, id := range []string{"argo-get", "argo-patch", "argo-delete"} {
		if checks[id] == nil || checks[id]["namespace"] != "argocd" || checks[id]["group"] != "argoproj.io" {
			t.Fatalf("%s: %v", id, checks[id])
		}
	}
	calls := h.canICalls()
	if !slices.ContainsFunc(calls, func(c []string) bool {
		return slices.Equal(c, []string{"--context=dev", "auth", "can-i", "get", "secrets", "--all-namespaces"})
	}) {
		t.Fatalf("all namespaces: %q", calls)
	}
	if !slices.ContainsFunc(calls, func(c []string) bool {
		return slices.Equal(c, []string{"--context=dev", "auth", "can-i", "patch", "applications.argoproj.io", "--namespace=argocd"})
	}) {
		t.Fatal("Argo CD patch check missing")
	}
	if checks["browse-list-pods"]["namespace"] != nil {
		t.Fatal("no namespace means all namespaces")
	}
}

func TestAccessCheckIsCachedUntilRefresh(t *testing.T) {
	h := &canIHandler{}
	f := servertest.NewArgs(t, h.handle)
	body := map[string]any{"context": "dev", "namespace": "apps"}
	f.Post("/api/access/check", body)
	first := len(h.canICalls())
	always := 0
	for _, c := range accessChecks {
		if !c.Argo && c.Addon == "" { // the others are skipped: this cluster has none of the products
			always++
		}
	}
	if first != always {
		t.Fatalf("%d checks asked, table has %d", first, always)
	}
	f.Post("/api/access/check", body)
	if len(h.canICalls()) != first {
		t.Fatal("the second answer comes from the cache")
	}
	f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "other"})
	if len(h.canICalls()) != 2*first {
		t.Fatal("another namespace is another answer")
	}
	f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "apps", "refresh": true})
	if len(h.canICalls()) != 3*first {
		t.Fatal("refresh bypasses the cache")
	}
}

func TestAccessCheckThroughSelfSubjectAccessReviews(t *testing.T) {
	var mu sync.Mutex
	var reviews []map[string]any
	servertest.WithLive(t, func(kubeContext, method, apiPath string, body any) (int, string, error) {
		if kubeContext != "dev" || method != "POST" {
			t.Errorf("%s %s", kubeContext, method)
		}
		switch apiPath {
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			attrs := body.(kobj.Obj)["spec"].(kobj.Obj)["resourceAttributes"].(kobj.Obj)
			mu.Lock()
			reviews = append(reviews, attrs)
			mu.Unlock()
			if attrs["resource"] == "secrets" && attrs["verb"] == "list" {
				return 201, `{"status":{"allowed":false,"reason":"RBAC: no rule allows list on secrets"}}`, nil
			}
			return 201, `{"status":{"allowed":true}}`, nil
		case "/apis/authentication.k8s.io/v1/selfsubjectreviews":
			return 201, `{"status":{"userInfo":{"username":"bob","groups":["devs"]}}}`, nil
		}
		t.Errorf("unexpected path %s", apiPath)
		return 404, `{}`, nil
	})
	h := &canIHandler{}
	f := servertest.NewArgs(t, h.handle)
	res := f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "monitoring"})
	checks := checkByID(t, res)
	if res.Value["user"] != "bob" || checks["helm"]["allowed"] != false || checks["helm"]["reason"] != "RBAC: no rule allows list on secrets" || checks["logs"]["allowed"] != true {
		t.Fatalf("%v", res.Value)
	}
	if len(h.canICalls()) != 0 {
		t.Fatal("kubectl auth can-i is only the fallback")
	}
	var logs map[string]any
	for _, r := range reviews {
		if r["subresource"] == "log" {
			logs = r
		}
	}
	if logs["namespace"] != "monitoring" || logs["resource"] != "pods" || logs["verb"] != "get" || logs["group"] != "" {
		t.Fatalf("log review %v", logs)
	}
	for _, r := range reviews {
		if r["resource"] == "nodes" && r["namespace"] != nil {
			t.Fatalf("cluster scoped checks carry no namespace: %v", r)
		}
	}
}

// An add-on's rows are asked about only in a cluster that runs it.
func TestAccessCheckAsksAboutTheAddonsTheClusterRuns(t *testing.T) {
	api := livetest.New()
	api.SetPageSize(500)
	livetest.SeedCluster(api, time.Now())
	livetest.SeedAddons(api, time.Now())
	api.Forbid("pods/proxy", true)
	f := servertest.NewLive(t, api, nil)
	checks := checkByID(t, f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "certs"}))
	health := checks["seaweedfs-health"]
	if health["allowed"] != false || health["namespace"] != "seaweedfs" || health["resource"] != "pods" || health["subresource"] != "proxy" || health["feature"] != "SeaweedFS health" {
		t.Errorf("%v", health)
	}
	renew := checks["addon-action-cert-manager"]
	if renew["allowed"] != true || renew["verb"] != "update" || renew["resource"] != "certificates" || renew["subresource"] != "status" || renew["group"] != "cert-manager.io" || renew["namespace"] != "certs" || renew["feature"] != "cert-manager: Renew now" {
		t.Errorf("%v", renew)
	}
	for _, id := range []string{"addon-action-flux", "addon-action-keda", "addon-action-external-secrets", "argo-get"} {
		if checks[id] != nil {
			t.Errorf("%s: this cluster does not run it", id)
		}
	}
	if checks["addons-find-workloads"]["namespace"] != nil || checks["addons-find-services"]["allowed"] != true || checks["port-forward"]["feature"] != "Port forwarding and consoles" || checks["secrets"]["feature"] != "Reveal a Secret, console sign-in" {
		t.Errorf("%v", checks)
	}
}

// While the cluster is too busy for the scan, the answer lacks the add-ons' rows; the next one has them.
func TestAccessCheckIsNotRememberedWithoutTheScan(t *testing.T) {
	h := &canIHandler{}
	var mu sync.Mutex
	busy := true
	f := servertest.NewArgs(t, func(args []string, o server.RunOptions) server.Result {
		mu.Lock()
		defer mu.Unlock()
		if slices.Contains(args, "can-i") {
			return h.handle(args, o)
		}
		if r, ok := servertest.DiscoveryOf(args, "externalsecrets.external-secrets.io"); ok && !busy {
			return r
		}
		return servertest.Fail("Error from server (Timeout): the server was unable to return a response in the time allotted")
	})
	body := map[string]any{"context": "dev", "namespace": "apps"}
	if checks := checkByID(t, f.Post("/api/access/check", body)); checks["logs"]["allowed"] != true || checks["addon-action-external-secrets"] != nil {
		t.Fatalf("%v", checks)
	}
	mu.Lock()
	busy = false
	mu.Unlock()
	if checks := checkByID(t, f.Post("/api/access/check", body)); checks["addon-action-external-secrets"]["allowed"] != true {
		t.Fatalf("the rows are still missing: %v", checks)
	}
}

func TestTheActionsOfAnAddonAreOneRow(t *testing.T) {
	want := map[string]string{
		"addon-action-flux":             "Flux: Reconcile now, Suspend, Resume patch kustomizations.kustomize.toolkit.fluxcd.io",
		"addon-action-keda":             "KEDA: Pause, Resume patch scaledobjects.keda.sh",
		"addon-action-external-secrets": "External Secrets: Sync now patch externalsecrets.external-secrets.io",
		"addon-action-cert-manager":     "cert-manager: Renew now update certificates.cert-manager.io",
	}
	for _, c := range accessChecks {
		if strings.HasPrefix(c.ID, "addon-action-") {
			if got := c.Feature + " " + c.Verb + " " + c.Resource + "." + c.Group; got != want[c.ID] {
				t.Errorf("%s: %s", c.ID, got)
			}
			delete(want, c.ID)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
}

func TestAccessCheckReportsAFailureOfEveryCheck(t *testing.T) {
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		return server.Result{Stderr: "Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1", Code: 2}
	})
	res := f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "apps"})
	if res.Status != 502 || res.Value["code"] != "credentials" {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
}

func TestAccessCheckValidatesItsInput(t *testing.T) {
	f := servertest.NewArgs(t, (&canIHandler{}).handle)
	for name, body := range map[string]map[string]any{
		"no context":    {"namespace": "apps"},
		"bad namespace": {"context": "dev", "namespace": "Not A Namespace"},
		"bad context":   {"context": 5, "namespace": "apps"},
	} {
		if res := f.Post("/api/access/check", body); res.Status != 400 {
			t.Errorf("%s: %d", name, res.Status)
		}
	}
	if len(f.Commands()) != 0 {
		t.Fatal("nothing may run for invalid input")
	}
}

func TestTheAccessMemoForgetsExpiredAnswers(t *testing.T) {
	// One entry per context and namespace ever asked: expired ones go when a new answer is stored,
	// so asking about many namespaces over a long session does not grow the memo for good.
	h := &canIHandler{whoami: "alice@example.com"}
	f := servertest.NewArgs(t, h.handle)
	memo := memoFor(f.B)
	memo.mu.Lock()
	if memo.m == nil {
		memo.m = map[string]accessMemo{}
	}
	for _, ns := range []string{"old-1", "old-2", "old-3"} {
		memo.m["dev\x00"+ns] = accessMemo{at: time.Now().Add(-2 * accessCacheTTL)}
	}
	memo.m["dev\x00recent"] = accessMemo{at: time.Now()}
	memo.mu.Unlock()
	f.Post("/api/access/check", map[string]any{"context": "dev", "namespace": "apps"})
	memo.mu.Lock()
	defer memo.mu.Unlock()
	keys := []string{}
	for k := range memo.m {
		keys = append(keys, strings.ReplaceAll(k, "\x00", "/"))
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"dev/apps", "dev/recent"}) {
		t.Fatalf("memo %v", keys)
	}
}
