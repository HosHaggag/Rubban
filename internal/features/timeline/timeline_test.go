package timeline

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

func configList(items ...map[string]any) server.Result {
	return servertest.Out(map[string]any{"items": items}, 0)
}

func TestTimelineConfigReturnsNamesAndWriteTimesButNeverSecretData(t *testing.T) {
	secret := map[string]any{
		"metadata": map[string]any{"name": "db-credentials", "namespace": "shop", "uid": "u2", "creationTimestamp": "2026-11-06T10:00:00Z",
			"annotations": map[string]any{"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"hunter":"aHVudGVyMg=="}}`},
			"managedFields": []any{
				map[string]any{"manager": "kubectl-edit", "operation": "Update", "time": "2026-11-06T12:00:00Z"},
				map[string]any{"manager": "kubectl-client-side-apply", "operation": "Update", "time": "2026-11-06T10:00:00Z"},
			}},
		"data": map[string]any{"hunter": "aHVudGVyMg=="},
	}
	cm := map[string]any{"metadata": map[string]any{"name": "storefront-config", "namespace": "shop", "creationTimestamp": "2026-11-06T09:00:00Z",
		"ownerReferences": []any{map[string]any{"kind": "HelmRelease", "name": "x"}, map[string]any{"kind": "Application", "name": "shop", "controller": true}},
		"managedFields":   []any{map[string]any{"manager": "argocd-controller", "operation": "Apply", "time": "2026-11-06T11:30:00Z"}, map[string]any{"manager": "no-time"}}}}
	x := servertest.New(t, func(c servertest.Call) server.Result {
		switch servertest.RawPath(c.Args) {
		case "/api/v1/namespaces/shop/configmaps":
			return configList(cm)
		case "/api/v1/namespaces/shop/secrets":
			return configList(secret)
		}
		return servertest.Fail("unexpected " + strings.Join(c.Args, " "))
	})
	res := x.Get("/api/timeline/config?context=prod&namespace=shop")
	if res.Status != 200 {
		t.Fatalf("status %d %s", res.Status, res.Raw)
	}
	for _, leak := range []string{"aHVudGVyMg", "hunter", "last-applied"} {
		if strings.Contains(string(res.Raw), leak) {
			t.Fatalf("payload leaks %q: %s", leak, res.Raw)
		}
	}
	var body struct {
		Items    []configEntry `json:"items"`
		Warnings []string      `json:"warnings"`
	}
	if err := json.Unmarshal(res.Raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 2 || len(body.Warnings) != 0 {
		t.Fatalf("items %+v warnings %v", body.Items, body.Warnings)
	}
	gotCM, gotSecret := body.Items[0], body.Items[1]
	if gotCM.Kind != "ConfigMap" || gotCM.Owner != "Application/shop" || len(gotCM.Writes) != 1 || gotCM.Writes[0].Operation != "Apply" || gotCM.Writes[0].Manager != "argocd-controller" {
		t.Fatalf("configmap %+v", gotCM)
	}
	if gotSecret.Kind != "Secret" || gotSecret.Name != "db-credentials" || len(gotSecret.Writes) != 2 || gotSecret.Writes[0].Time != "2026-11-06T10:00:00Z" || gotSecret.Writes[1].Manager != "kubectl-edit" {
		t.Fatalf("secret writes are sorted by time: %+v", gotSecret)
	}
	for _, c := range x.Commands() {
		if !servertest.HasArg(c.Args, "--context=prod") {
			t.Fatalf("context missing: %v", c.Args)
		}
	}
}

func TestTimelineConfigToleratesAForbiddenSecretListAndValidatesInput(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if strings.HasSuffix(servertest.RawPath(c.Args), "/secrets") {
			return servertest.Fail(`Error from server (Forbidden): secrets is forbidden: User "dev" cannot list resource "secrets"`)
		}
		return configList(map[string]any{"metadata": map[string]any{"name": "app", "namespace": "a"}})
	})
	res := x.Get("/api/timeline/config?context=dev&namespace=*")
	if res.Status != 200 {
		t.Fatalf("status %d %s", res.Status, res.Raw)
	}
	if items := res.Value["items"].([]any); len(items) != 1 {
		t.Fatalf("items %v", items)
	}
	if w := res.Value["warnings"].([]any); len(w) != 1 || !strings.HasPrefix(w[0].(string), "Secrets: ") {
		t.Fatalf("warnings %v", w)
	}
	if paths := []string{servertest.RawPath(x.Commands()[0].Args), servertest.RawPath(x.Commands()[1].Args)}; !(strings.HasPrefix(paths[0], "/api/v1/configmaps") || strings.HasPrefix(paths[1], "/api/v1/configmaps")) {
		t.Fatalf("all namespaces lists the cluster-wide collection: %v", paths)
	}

	down := servertest.New(t, func(servertest.Call) server.Result { return servertest.Fail("Unable to connect to the server") })
	if res := down.Get("/api/timeline/config?context=dev&namespace=a"); res.Status < 400 {
		t.Fatalf("both lists failing is an error: %d %s", res.Status, res.Raw)
	}
	for _, route := range []string{"/api/timeline/config", "/api/timeline/config?context=dev&namespace=Bad_NS", "/api/timeline/helm", "/api/timeline/helm?context=dev&namespace=../x"} {
		if res := down.Get(route); res.Status != 400 {
			t.Fatalf("%s: %d", route, res.Status)
		}
	}
}

func TestTimelineHelmReadsTheHistoryOfEveryReleaseInScope(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		switch c.Args[0] {
		case "list":
			return servertest.Out([]any{
				map[string]any{"name": "search", "namespace": "data", "chart": "shop-search-1.3.0", "status": "deployed", "updated": "2026-11-06 17:16:51.6 +0300 +03"},
				map[string]any{"name": "recommendations", "namespace": "shop", "chart": "shop-search-1.4.0", "status": "deployed", "updated": "2026-11-06 17:20:00.0 +0300 +03"},
				map[string]any{"name": "Bad Name", "namespace": "shop"},
			}, 0)
		case "history":
			if servertest.HasArg(c.Args, "recommendations") {
				return servertest.Out([]any{
					map[string]any{"revision": 1, "updated": "2026-11-06T17:16:52+03:00", "status": "superseded", "chart": "shop-search-1.3.0", "app_version": "2.4.0", "description": "Install complete"},
					map[string]any{"revision": 2, "updated": "2026-11-06T17:20:00+03:00", "status": "deployed", "chart": "shop-search-1.4.0", "app_version": "2.5.0", "description": "Upgrade complete"},
				}, 0)
			}
			return servertest.Fail("Error: release: not found")
		}
		return servertest.Fail("unexpected")
	})
	res := x.Get("/api/timeline/helm?context=prod&namespace=*")
	if res.Status != 200 {
		t.Fatalf("status %d %s", res.Status, res.Raw)
	}
	var body struct {
		Releases []helmTimelineRelease `json:"releases"`
		Warnings []string              `json:"warnings"`
	}
	if err := json.Unmarshal(res.Raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Releases) != 2 || body.Releases[0].Name != "recommendations" {
		t.Fatalf("newest release first, invalid names skipped: %+v", body.Releases)
	}
	rec := body.Releases[0]
	if len(rec.History) != 2 || rec.History[1].Revision != 2 || rec.History[1].AppVersion != "2.5.0" || rec.History[1].Chart != "shop-search-1.4.0" {
		t.Fatalf("history %+v", rec.History)
	}
	if body.Releases[1].Error == "" || len(body.Warnings) != 1 || !strings.Contains(body.Warnings[0], "data/search") {
		t.Fatalf("a failed history is a warning, not a failure: %+v %v", body.Releases[1], body.Warnings)
	}
	list := helmCalls(x, "list")
	if len(list) != 1 || !servertest.HasArg(list[0].Args, "--all-namespaces") || !servertest.HasArg(list[0].Args, "--kube-context=prod") {
		t.Fatalf("list %v", list)
	}
	if servertest.HasArg(list[0].Args, "--all") || !servertest.HasArg(list[0].Args, "--uninstalling") || !servertest.HasArg(list[0].Args, "--superseded") {
		t.Fatalf("list must use the state flags Helm 3 and 4 share, not --all: %v", list[0].Args)
	}
	for _, h := range helmCalls(x, "history") {
		if !servertest.HasArg(h.Args, "--max=10") || !servertest.HasArg(h.Args, "--output=json") || !servertest.HasArg(h.Args, "--kube-context=prod") {
			t.Fatalf("history args %v", h.Args)
		}
	}
	if !servertest.HasArg(helmCalls(x, "history")[0].Args, "--namespace=shop") && !servertest.HasArg(helmCalls(x, "history")[1].Args, "--namespace=shop") {
		t.Fatal("history runs in the release's namespace")
	}
}

// The 40 releases whose history is read are the newest by time, not by the text Helm prints, which is in
// the zone each release was deployed from.
func TestTimelineHelmOrdersReleasesOfSeveralZonesByTime(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "list" {
			return servertest.Out([]any{
				map[string]any{"name": "from-riyadh", "namespace": "shop", "updated": "2026-12-28 17:59:51.6 +0300 +03"}, // 14:59 UTC
				map[string]any{"name": "from-ci", "namespace": "shop", "updated": "2026-12-28 15:30:00 +0000 UTC"},
				map[string]any{"name": "from-new-york", "namespace": "shop", "updated": "2026-12-28 11:15:00 -0500 EST"}, // 16:15 UTC
				map[string]any{"name": "never", "namespace": "shop", "updated": "-"},
			}, 0)
		}
		return servertest.Out([]any{}, 0)
	})
	var names []string
	for _, r := range x.Get("/api/timeline/helm?context=prod&namespace=*").Value["releases"].([]any) {
		names = append(names, r.(map[string]any)["name"].(string))
	}
	if want := []string{"from-new-york", "from-ci", "from-riyadh", "never"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("order %v, want %v", names, want)
	}
}

func TestTimelineHelmDegradesToAWarning(t *testing.T) {
	x := servertest.New(t, func(servertest.Call) server.Result { return servertest.Fail("Error: Kubernetes cluster unreachable") })
	res := x.Get("/api/timeline/helm?context=prod&namespace=shop")
	if res.Status != 200 || len(res.Value["releases"].([]any)) != 0 || !strings.Contains(res.Value["warnings"].([]any)[0].(string), "cluster unreachable") {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if !servertest.HasArg(helmCalls(x, "list")[0].Args, "--namespace=shop") {
		t.Fatalf("namespace scope %v", helmCalls(x, "list")[0].Args)
	}
}

func TestInt64OfAny(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int64
	}{{float64(3), 3}, {json.Number("4"), 4}, {"12", 12}, {"x1", 0}, {nil, 0}, {int64(7), 7}} {
		if got := int64OfAny(c.in); got != c.want {
			t.Fatalf("%v: %d", c.in, got)
		}
	}
}

func helmCalls(x *servertest.Fixture, first string) []servertest.Call {
	return x.Find(func(a []string) bool { return len(a) > 0 && a[0] == first })
}
