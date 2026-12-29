package helm_test

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/HosHaggag/rubban/internal/features/helm"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

func helmCalls(x *servertest.Fixture, first string) []servertest.Call {
	return x.Find(func(a []string) bool { return len(a) > 0 && a[0] == first })
}

func TestHelmListUsesAllNamespacesAndToleratesAnEmptyRepositoryList(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "repo" {
			return server.Result{Stderr: "no repositories to show", Code: 1}
		}
		return servertest.Out([]any{map[string]any{"name": "web"}}, 0)
	})
	res := x.Get("/api/helm?context=dev&namespace=*")
	if res.Status != 200 {
		t.Fatalf("status %d %s", res.Status, res.Raw)
	}
	if !reflect.DeepEqual(res.Value["releases"], []any{map[string]any{"name": "web"}}) || !reflect.DeepEqual(res.Value["repositories"], []any{}) || !reflect.DeepEqual(res.Value["warnings"], []any{}) {
		t.Fatalf("body %s", res.Raw)
	}
	list := helmCalls(x, "list")
	if len(list) != 1 || !servertest.HasArg(list[0].Args, "--all-namespaces") || !servertest.HasArg(list[0].Args, "--kube-context=dev") || list[0].Command != "test-helm" {
		t.Fatalf("list call %v", list)
	}
	// Helm 4 removed `list --all`; the six state flags select the same releases on Helm 3 and 4.
	if servertest.HasArg(list[0].Args, "--all") {
		t.Fatalf("list passes --all, which Helm 4 rejects: %v", list[0].Args)
	}
	for _, state := range []string{"--deployed", "--failed", "--pending", "--superseded", "--uninstalled", "--uninstalling"} {
		if !servertest.HasArg(list[0].Args, state) {
			t.Fatalf("list misses %s: %v", state, list[0].Args)
		}
	}
	one := x.Get("/api/helm?context=dev&namespace=apps")
	if one.Status != 200 || !servertest.HasArg(helmCalls(x, "list")[1].Args, "--namespace=apps") {
		t.Fatalf("namespace list %d %v", one.Status, helmCalls(x, "list"))
	}
}

// `helm list` returns the first 256 releases by name unless --max says otherwise, without a word about
// the rest: a cluster with more would look as if the others were not installed.
func TestHelmListReturnsEveryReleaseOfALargeCluster(t *testing.T) {
	releases := make([]any, 300)
	for i := range releases {
		releases[i] = map[string]any{"name": fmt.Sprintf("release-%03d", i)}
	}
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "list" && !servertest.HasArg(c.Args, "--max=0") {
			return servertest.Out(releases[:256], 0)
		}
		return servertest.Out(releases, 0)
	})
	if got := x.Get("/api/helm?context=dev&namespace=*").Value["releases"].([]any); len(got) != len(releases) {
		t.Fatalf("%d of %d releases listed: %v", len(got), len(releases), helmCalls(x, "list")[0].Args)
	}
}

// `helm list` prints when a release was updated as Go prints a time, in the zone it was deployed from. The
// page could read only the UTC ones, so a release upgraded from a laptop in Riyadh showed the raw text and
// sorted as the oldest.
func TestHelmListGivesTimesThatAnyZoneCanBeReadFrom(t *testing.T) {
	want := map[string]string{
		"2026-12-28 17:59:51.075374633 +0300 +03": "2026-12-28T17:59:51+03:00",
		"2026-12-28 17:59:51 +0300 +0300":         "2026-12-28T17:59:51+03:00",
		"2026-07-01 09:00:00.5 -0400 EDT":         "2026-07-01T09:00:00-04:00",
		"2026-12-28 05:45:00 +0545 +0545":         "2026-12-28T05:45:00+05:45",
		"2026-11-28 21:03:00 +0000 UTC":           "2026-11-28T21:03:00Z",
		"2026-11-28T21:03:00Z":                    "2026-11-28T21:03:00Z",
		"-":                                       "-",
	}
	var releases []any
	for text := range want {
		releases = append(releases, map[string]any{"name": text, "updated": text})
	}
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "list" {
			return servertest.Out(releases, 0)
		}
		return servertest.Out([]any{}, 0)
	})
	for _, r := range x.Get("/api/helm?context=dev&namespace=*").Value["releases"].([]any) {
		if release := r.(map[string]any); release["updated"] != want[release["name"].(string)] {
			t.Errorf("%q became %q, want %q", release["name"], release["updated"], want[release["name"].(string)])
		}
	}
}

func TestHelmListFailureAndRepositoryWarning(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "list" {
			return servertest.Fail("Error: Kubernetes cluster unreachable")
		}
		return servertest.Out([]any{}, 0)
	})
	res := x.Get("/api/helm?context=dev")
	if res.Status != 502 || !strings.Contains(res.Value["error"].(string), "cluster unreachable") {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if x.Get("/api/helm").Status != 400 {
		t.Fatal("context is required")
	}
}

func TestHelmChartBrowserListsChartsAndReportsAnEmptySetupWithoutFailing(t *testing.T) {
	charts := []any{map[string]any{"name": "bitnami/nginx", "version": "18.1.0", "app_version": "1.27.1", "description": "NGINX Open Source"}}
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "search" {
			return servertest.Out(charts, 0)
		}
		return servertest.Out([]any{map[string]any{"name": "bitnami", "url": "https://charts.bitnami.com/bitnami"}}, 0)
	})
	res := x.Get("/api/helm/charts")
	if res.Status != 200 || !reflect.DeepEqual(res.Value["charts"], charts) {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if res.Value["repositories"].([]any)[0].(map[string]any)["name"] != "bitnami" {
		t.Fatalf("repositories %v", res.Value["repositories"])
	}
	search := helmCalls(x, "search")[0]
	if !reflect.DeepEqual(search.Args, []string{"search", "repo", "--output=json"}) || search.Command != "test-helm" {
		t.Fatalf("search %v", search)
	}

	none := servertest.New(t, func(servertest.Call) server.Result { return servertest.Fail("Error: no repositories configured") })
	empty := none.Get("/api/helm/charts")
	if empty.Status != 200 || !reflect.DeepEqual(empty.Value, map[string]any{"charts": []any{}, "repositories": []any{}, "warnings": []any{}}) {
		t.Fatalf("%d %s", empty.Status, empty.Raw)
	}
	broken := servertest.New(t, func(servertest.Call) server.Result { return servertest.Fail("Error: repo index is corrupt") })
	if w := broken.Get("/api/helm/charts").Value["warnings"].([]any); len(w) != 2 || w[0] != "Error: repo index is corrupt" {
		t.Fatalf("warnings %v", w)
	}
}

func TestHelmChartDetails(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		switch c.Args[0] + " " + c.Args[1] {
		case "show readme":
			return server.Result{Stdout: "# nginx"}
		case "show values":
			return servertest.Fail("Error: values missing")
		}
		return servertest.Out([]any{
			map[string]any{"name": "bitnami/nginx", "version": "18.1.0", "app_version": "1.27.1", "description": "NGINX"},
			map[string]any{"name": "bitnami/nginx-ingress", "version": "9.9.9"},
			map[string]any{"name": "bitnami/nginx", "version": "18.0.0"},
		}, 0)
	})
	res := x.Get("/api/helm/chart?chart=bitnami/nginx")
	if res.Status != 200 {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if res.Value["version"] != "18.1.0" || res.Value["readme"] != "# nginx" || res.Value["values"] != "" {
		t.Fatalf("body %s", res.Raw)
	}
	versions := res.Value["versions"].([]any)
	if !reflect.DeepEqual(versions[0], map[string]any{"version": "18.1.0", "appVersion": "1.27.1", "description": "NGINX"}) || len(versions) != 2 {
		t.Fatalf("versions %v", versions)
	}
	if w := res.Value["warnings"].([]any); len(w) != 1 || !strings.Contains(w[0].(string), "values missing") {
		t.Fatalf("warnings %v", w)
	}
	show := x.Find(func(a []string) bool { return a[0] == "show" && a[1] == "readme" })
	if len(show) != 1 || show[0].Opts.MaxBytes != 4*1024*1024 {
		t.Fatalf("show readme %v", show)
	}
	pinned := x.Get("/api/helm/chart?chart=bitnami/nginx&version=17.0.0")
	if pinned.Value["version"] != "17.0.0" {
		t.Fatalf("version %v", pinned.Value["version"])
	}
	if !servertest.HasArg(x.Find(func(a []string) bool { return a[0] == "show" })[len(x.Find(func(a []string) bool { return a[0] == "show" }))-1].Args, "--version=17.0.0") {
		t.Fatal("version flag not passed")
	}
	for _, bad := range []string{"nginx", "../x/y", "a/b/c", "-x/y"} {
		if r := x.Get("/api/helm/chart?chart=" + bad); r.Status != 400 {
			t.Fatalf("%s: %d", bad, r.Status)
		}
	}
}

func TestHelmReleaseDetails(t *testing.T) {
	manifest := "---\n# Source: web/templates/svc.yaml\napiVersion: v1\nkind: Service\nmetadata:\n  name: web\n  namespace: apps\n---\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n---\n\n---\nnot: [valid\n---\nkind: Orphan\n"
	x := servertest.New(t, func(c servertest.Call) server.Result {
		switch {
		case c.Args[0] == "get" && c.Args[1] == "values" && servertest.HasArg(c.Args, "--all"):
			return server.Result{Stdout: "all: true\n"}
		case c.Args[0] == "get" && c.Args[1] == "values":
			return server.Result{Stdout: "replicas: 2\n"}
		case c.Args[0] == "get" && c.Args[1] == "notes":
			return server.Result{Stderr: "Error: no notes", Code: 1}
		case c.Args[0] == "get" && c.Args[1] == "manifest":
			return server.Result{Stdout: manifest}
		case c.Args[0] == "history":
			return servertest.Out([]any{map[string]any{"revision": 1}}, 0)
		}
		return servertest.Fail("unexpected")
	})
	res := x.Get("/api/helm/release?context=dev&namespace=apps&name=web")
	if res.Status != 200 {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if res.Value["values"] != "replicas: 2\n" || res.Value["allValues"] != "all: true\n" || res.Value["notes"] != "" {
		t.Fatalf("body %s", res.Raw)
	}
	want := []any{
		map[string]any{"apiVersion": "v1", "kind": "Service", "name": "web", "namespace": "apps"},
		map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "name": "web", "namespace": ""},
	}
	if !reflect.DeepEqual(res.Value["resources"], want) {
		t.Fatalf("resources %v", res.Value["resources"])
	}
	history := helmCalls(x, "history")[0]
	if !reflect.DeepEqual(history.Args, []string{"history", "web", "--kube-context=dev", "--namespace=apps", "--max=50", "--output=json"}) {
		t.Fatalf("history %v", history.Args)
	}
	manifestCall := x.Find(func(a []string) bool { return a[0] == "get" && a[1] == "manifest" })[0]
	if manifestCall.Opts.MaxBytes != 16*1024*1024 {
		t.Fatal("manifest cap")
	}
	if len(helmCalls(x, "get")) != 4 {
		t.Fatalf("get calls %d", len(helmCalls(x, "get")))
	}

	// Only a history failure is fatal.
	failing := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "history" {
			return servertest.Fail("Error: release: not found")
		}
		return servertest.Fail("other failure")
	})
	if r := failing.Get("/api/helm/release?context=dev&namespace=apps&name=web"); r.Status != 502 || !strings.Contains(r.Value["error"].(string), "not found") {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if r := x.Get("/api/helm/release?context=dev&namespace=apps&name=-bad"); r.Status != 400 {
		t.Fatalf("bad name %d", r.Status)
	}
}

func TestHelmMutationsValidateActionsAndSendValuesOnStdin(t *testing.T) {
	x := servertest.New(t, func(servertest.Call) server.Result { return server.Result{Stdout: "release updated"} })
	values := "replicaCount: 2\n"
	res := x.Post("/api/helm", map[string]any{"action": "upgrade", "context": "dev", "namespace": "apps", "name": "web", "chart": "stable/web", "version": "1.2.3", "values": values})
	if res.Status != 200 || res.Value["output"] != "release updated" {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	last := x.Last()
	if !reflect.DeepEqual(last.Args, []string{"upgrade", "web", "stable/web", "--kube-context=dev", "--namespace=apps", "--version=1.2.3", "--reset-values", "--values=-"}) {
		t.Fatalf("args %v", last.Args)
	}
	if last.Opts.Input != values || last.Command != "test-helm" {
		t.Fatalf("opts %+v", last)
	}
	for name, body := range map[string]map[string]any{
		"unknown action":     {"action": "plugin", "name": "x"},
		"file url":           {"action": "repo-add", "repo": "x", "url": "file:///private/file"},
		"credentials in url": {"action": "repo-add", "repo": "x", "url": "https://user:pass@example.com/"},
		"fragment in url":    {"action": "repo-add", "repo": "x", "url": "https://example.com/#x"},
		"no scheme":          {"action": "repo-add", "repo": "x", "url": "example.com"},
		"chart traversal":    {"action": "install", "context": "dev", "name": "x", "chart": "../private"},
		"bad revision":       {"action": "rollback", "context": "dev", "name": "x", "revision": 0},
		"values not text":    {"action": "install", "context": "dev", "name": "x", "chart": "a/b", "values": 5},
		"values invalid":     {"action": "install", "context": "dev", "name": "x", "chart": "a/b", "values": "a: [b"},
		"missing release":    {"action": "uninstall", "context": "dev"},
	} {
		if r := x.Post("/api/helm", body); r.Status != 400 {
			t.Fatalf("%s: status %d %s", name, r.Status, r.Raw)
		}
	}
	before := len(x.Commands())
	if r := x.Post("/api/helm", map[string]any{"action": "repo-add", "repo": "public", "url": "https://charts.example.com"}); r.Status != 200 {
		t.Fatalf("repo-add %d", r.Status)
	}
	if len(x.Commands()) != before+1 || !reflect.DeepEqual(x.Last().Args, []string{"repo", "add", "public", "https://charts.example.com/"}) {
		t.Fatalf("repo add args %v", x.Last().Args)
	}
	cases := []struct {
		body map[string]any
		want []string
	}{
		{map[string]any{"action": "repo-remove", "repo": "bitnami"}, []string{"repo", "remove", "bitnami"}},
		{map[string]any{"action": "repo-update"}, []string{"repo", "update"}},
		{map[string]any{"action": "repo-update", "repo": "bitnami"}, []string{"repo", "update", "bitnami"}},
		{map[string]any{"action": "uninstall", "context": "dev", "namespace": "apps", "name": "web"}, []string{"uninstall", "web", "--kube-context=dev", "--namespace=apps"}},
		{map[string]any{"action": "rollback", "context": "dev", "namespace": "apps", "name": "web", "revision": "3"}, []string{"rollback", "web", "3", "--kube-context=dev", "--namespace=apps"}},
		{map[string]any{"action": "install", "context": "dev", "name": "web", "chart": "oci://registry.example.com/charts/web"}, []string{"install", "web", "oci://registry.example.com/charts/web", "--kube-context=dev"}},
	}
	for _, c := range cases {
		if r := x.Post("/api/helm", c.body); r.Status != 200 {
			t.Fatalf("%v: %d %s", c.body, r.Status, r.Raw)
		}
		if got := x.Last().Args; !reflect.DeepEqual(got, c.want) || x.Last().Opts.Input != "" {
			t.Fatalf("args %v, want %v", got, c.want)
		}
	}
	// Values are ignored for uninstall and rollback.
	x.Post("/api/helm", map[string]any{"action": "uninstall", "context": "dev", "name": "web", "values": 5})
	if servertest.HasArg(x.Last().Args, "--values=-") {
		t.Fatal("values sent on uninstall")
	}
}

// Helm keeps the release's current values when the ones it is given are empty, so an emptied Values box
// changed nothing. Values that are sent replace the release's own, none included; values that are not
// sent leave them as they are.
func TestHelmUpgradeReplacesTheValuesItIsGivenEvenWithNone(t *testing.T) {
	x := servertest.New(t, func(servertest.Call) server.Result { return server.Result{Stdout: "ok"} })
	upgrade := map[string]any{"action": "upgrade", "context": "dev", "namespace": "apps", "name": "web", "chart": "stable/web"}
	for _, values := range []string{"", "{}", "null", "# nothing"} {
		upgrade["values"] = values
		x.Post("/api/helm", upgrade)
		if last := x.Last(); !servertest.HasArg(last.Args, "--reset-values") || !servertest.HasArg(last.Args, "--values=-") || last.Opts.Input != values {
			t.Errorf("values %q: %v, input %q", values, last.Args, last.Opts.Input)
		}
	}
	delete(upgrade, "values")
	x.Post("/api/helm", upgrade)
	if args := x.Last().Args; servertest.HasArg(args, "--reset-values") || servertest.HasArg(args, "--values=-") {
		t.Errorf("without values: %v", args)
	}
	x.Post("/api/helm", map[string]any{"action": "install", "context": "dev", "name": "web", "chart": "stable/web", "values": ""})
	if args := x.Last().Args; servertest.HasArg(args, "--reset-values") {
		t.Errorf("install has no such flag: %v", args)
	}
}

// Helm gives each hook of a chart five minutes. Stopped before that, it is stopped in the middle: on
// Windows, where it cannot be asked to stop, the release stays pending and refuses the next upgrade. So
// Rubban waits long enough for several hooks and leaves the giving up to Helm.
func TestHelmIsNotStoppedBeforeItsOwnHookLimit(t *testing.T) {
	const hookLimit = 5 * time.Minute
	x := servertest.New(t, func(servertest.Call) server.Result { return server.Result{Stdout: "ok"} })
	for _, body := range []map[string]any{
		{"action": "install", "chart": "stable/web"}, {"action": "upgrade", "chart": "stable/web"},
		{"action": "rollback", "revision": 2}, {"action": "uninstall"},
	} {
		body["context"], body["namespace"], body["name"] = "dev", "apps", "web"
		if r := x.Post("/api/helm", body); r.Status != 200 {
			t.Fatalf("%v: %d %s", body["action"], r.Status, r.Raw)
		}
		if limit := x.Last().Opts.Timeout; limit < 6*hookLimit {
			t.Errorf("%v is stopped after %v; one hook may take %v", body["action"], limit, hookLimit)
		}
	}
	x.Post("/api/helm", map[string]any{"action": "repo-update"})
	if limit := x.Last().Opts.Timeout; limit != hookLimit {
		t.Errorf("a repository update runs no hooks: %v", limit)
	}
}

func TestHelmOutputCombinesStdoutAndStderr(t *testing.T) {
	x := servertest.New(t, func(servertest.Call) server.Result { return server.Result{Stdout: "out\n", Stderr: "warn\n"} })
	res := x.Post("/api/helm", map[string]any{"action": "uninstall", "context": "dev", "name": "web"})
	if res.Value["output"] != "out\nwarn\n" {
		t.Fatalf("%s", res.Raw)
	}
}

// Every Helm command for a cluster names that cluster exactly once, as --kube-context, and a value
// from the client that looks like a flag either stays inside its own argument or is refused before
// helm runs. A stray `--kubeconfig`, `--post-renderer` (which runs a program) or second
// `--kube-context` would send the command elsewhere or run something.
func TestHelmContextIsAlwaysExplicitAndValuesNeverBecomeFlags(t *testing.T) {
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if c.Args[0] == "history" || c.Args[0] == "list" || (len(c.Args) > 1 && c.Args[1] == "list") {
			return servertest.Out([]any{}, 0)
		}
		return server.Result{Stdout: "ok"}
	})
	const ctx = "prod eu --kubeconfig=/tmp/other"
	clusterCalls := []func(){
		func() { x.Get("/api/helm?context=" + url.QueryEscape(ctx) + "&namespace=*") },
		func() { x.Get("/api/helm/release?context=" + url.QueryEscape(ctx) + "&namespace=apps&name=web") },
		func() {
			x.Post("/api/helm", map[string]any{"action": "upgrade", "context": ctx, "namespace": "apps", "name": "web", "chart": "stable/web", "version": "1.0 --post-renderer=/bin/sh"})
		},
		func() {
			x.Post("/api/helm", map[string]any{"action": "uninstall", "context": ctx, "namespace": "apps", "name": "web"})
		},
		func() {
			x.Post("/api/helm", map[string]any{"action": "rollback", "context": ctx, "namespace": "apps", "name": "web", "revision": 2})
		},
	}
	known := []string{"--kube-context=", "--namespace=", "--version=", "--values=", "--output=", "--max=", "--all", "--all-namespaces", "--deployed", "--failed", "--pending", "--superseded", "--uninstalled", "--uninstalling"}
	for i, call := range clusterCalls {
		before := len(x.Commands())
		call()
		calls := x.Commands()[before:]
		for _, c := range calls {
			if c.Args[0] == "repo" {
				continue
			}
			contexts := 0
			for _, a := range c.Args {
				if strings.HasPrefix(a, "--kube-context") {
					contexts++
					if a != "--kube-context="+ctx {
						t.Errorf("call %d: %q", i, a)
					}
				}
				if strings.HasPrefix(a, "-") && !slices.ContainsFunc(known, func(k string) bool { return a == k || (strings.HasSuffix(k, "=") && strings.HasPrefix(a, k)) }) {
					t.Errorf("call %d: unexpected flag %q in %v", i, a, c.Args)
				}
			}
			if contexts != 1 {
				t.Errorf("call %d names the cluster %d times: %v", i, contexts, c.Args)
			}
		}
		if len(calls) == 0 {
			t.Errorf("call %d ran nothing", i)
		}
	}
	// Names, charts and namespaces that start like a flag are refused before helm runs.
	before := len(x.Commands())
	for name, body := range map[string]map[string]any{
		"flag as release":   {"action": "uninstall", "context": "dev", "name": "--post-renderer=/bin/sh"},
		"flag as chart":     {"action": "install", "context": "dev", "name": "web", "chart": "--post-renderer=/bin/sh"},
		"absolute chart":    {"action": "install", "context": "dev", "name": "web", "chart": "/etc/charts/web"},
		"drive chart":       {"action": "install", "context": "dev", "name": "web", "chart": `C:\charts\web`},
		"flag as namespace": {"action": "uninstall", "context": "dev", "namespace": "--all-namespaces", "name": "web"},
		"flag as repo":      {"action": "repo-remove", "repo": "--debug"},
		"no context":        {"action": "uninstall", "namespace": "apps", "name": "web"},
	} {
		if r := x.Post("/api/helm", body); r.Status != 400 {
			t.Errorf("%s: status %d %s", name, r.Status, r.Raw)
		}
	}
	if r := x.Get("/api/helm/release?context=dev&namespace=apps&name=--all"); r.Status != 400 {
		t.Errorf("flag as release name in details: %d", r.Status)
	}
	if got := x.Commands()[before:]; len(got) != 0 {
		t.Fatalf("helm ran for a refused request: %v", got)
	}
}
