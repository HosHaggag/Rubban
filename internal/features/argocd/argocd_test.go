package argocd_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	_ "github.com/HosHaggag/rubban/internal/features/argocd"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// argoNorm round-trips a value through JSON so numbers and maps compare the way the API sees them.
func argoNorm(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func argoPatchOf(t *testing.T, c servertest.Call) any {
	t.Helper()
	for _, a := range c.Args {
		if text, ok := strings.CutPrefix(a, "--patch="); ok {
			var v any
			if err := json.Unmarshal([]byte(text), &v); err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatalf("no --patch in %v", c.Args)
	return nil
}

func TestArgoCDActions(t *testing.T) {
	app := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
		"metadata": map[string]any{"name": "web", "namespace": "argocd", "resourceVersion": "42", "finalizers": []any{"resources-finalizer.argocd.argoproj.io/background", "example.com/keep"}},
		"spec":     map[string]any{"project": "default", "source": map[string]any{"repoURL": "https://git.example/apps.git", "path": "web"}},
		"status": map[string]any{
			"history":        []any{map[string]any{"id": 3, "revision": "abc123", "source": map[string]any{"repoURL": "https://git.example/apps.git", "path": "web"}}},
			"operationState": map[string]any{"phase": "Succeeded"},
		},
	}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range app {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	current := app
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		if slices.Contains(args, "get") {
			return servertest.Out(current, 0)
		}
		return servertest.Out("done", 0)
	})
	post := func(body map[string]any) servertest.Response {
		merged := map[string]any{"context": "dev", "namespace": "argocd", "name": "web"}
		for k, v := range body {
			merged[k] = v
		}
		return f.Post("/api/argocd", merged)
	}
	base := []string{"--context=dev", "--namespace=argocd"}
	want := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }

	if r := post(map[string]any{"action": "hard-refresh"}); r.Status != 200 {
		t.Fatalf("hard-refresh %d %v", r.Status, r.Value)
	}
	if got := f.Last().Args; !reflect.DeepEqual(got, want("annotate", "applications.argoproj.io", "web", "argocd.argoproj.io/refresh=hard", "--overwrite")) {
		t.Fatalf("hard refresh args %v", got)
	}
	post(map[string]any{"action": "refresh"})
	if args := f.Last().Args; args[len(args)-2] != "argocd.argoproj.io/refresh=normal" {
		t.Fatalf("refresh args %v", args)
	}

	r := post(map[string]any{"action": "sync", "options": map[string]any{
		"prune": true, "serverSideApply": true, "prunePropagationPolicy": "background", "revision": "v1.2.3", "retry": true, "retryLimit": 3,
		"resources": []any{map[string]any{"group": "apps", "kind": "Deployment", "name": "web", "namespace": "apps"}},
	}})
	if r.Status != 200 || r.Value["output"] != "web: sync requested to v1.2.3" {
		t.Fatalf("sync %d %v", r.Status, r.Value)
	}
	if got := f.Last().Args[:6]; !reflect.DeepEqual(got, want("patch", "applications.argoproj.io", "web", "--type=merge")) {
		t.Fatalf("patch args %v", got)
	}
	wantOp := map[string]any{"metadata": map[string]any{"resourceVersion": "42"}, "operation": map[string]any{
		"initiatedBy": map[string]any{"username": "rubban"},
		"sync": map[string]any{
			"prune": true, "dryRun": false, "syncStrategy": map[string]any{"hook": map[string]any{"force": false}},
			"syncOptions": []any{"ServerSideApply=true", "PrunePropagationPolicy=background"}, "revision": "v1.2.3",
			"resources": []any{map[string]any{"group": "apps", "kind": "Deployment", "name": "web", "namespace": "apps"}},
		},
		"retry": map[string]any{"limit": 3, "backoff": map[string]any{"duration": "5s", "factor": 2, "maxDuration": "3m"}},
	}}
	if got := argoPatchOf(t, f.Last()); !reflect.DeepEqual(got, argoNorm(t, wantOp)) {
		t.Fatalf("sync patch %v", got)
	}
	r = post(map[string]any{"action": "sync", "options": map[string]any{"applyOnly": true, "force": true, "dryRun": true}})
	if r.Value["output"] != "web: dry-run sync requested" {
		t.Fatalf("dry run message %v", r.Value)
	}
	op := argoPatchOf(t, f.Last()).(map[string]any)["operation"].(map[string]any)["sync"]
	if !reflect.DeepEqual(op, argoNorm(t, map[string]any{"prune": false, "dryRun": true, "syncStrategy": map[string]any{"apply": map[string]any{"force": true}}})) {
		t.Fatalf("apply-only sync %v", op)
	}
	for _, options := range []any{
		map[string]any{"revision": "--upload-pack=x"}, map[string]any{"revision": "a b"}, map[string]any{"prunePropagationPolicy": "now"},
		map[string]any{"resources": []any{map[string]any{"kind": "Deployment", "name": "-x"}}}, map[string]any{"resources": "all"},
	} {
		if r := post(map[string]any{"action": "sync", "options": options}); r.Status != 400 {
			t.Fatalf("options %v: %d", options, r.Status)
		}
	}

	post(map[string]any{"action": "rollback", "id": 3, "prune": true})
	op = argoPatchOf(t, f.Last()).(map[string]any)["operation"].(map[string]any)["sync"]
	wantRollback := map[string]any{"prune": true, "dryRun": false, "syncStrategy": map[string]any{"apply": map[string]any{}}, "revision": "abc123", "source": map[string]any{"repoURL": "https://git.example/apps.git", "path": "web"}}
	if !reflect.DeepEqual(op, argoNorm(t, wantRollback)) {
		t.Fatalf("rollback %v", op)
	}
	if r := post(map[string]any{"action": "rollback", "id": 9}); r.Status != 404 {
		t.Fatalf("missing history %d", r.Status)
	}

	if r := post(map[string]any{"action": "auto-sync", "enabled": false}); r.Value["output"] != "web: auto-sync off" {
		t.Fatalf("auto-sync off %v", r.Value)
	}
	if got := argoPatchOf(t, f.Last()); !reflect.DeepEqual(got, argoNorm(t, map[string]any{"spec": map[string]any{"syncPolicy": map[string]any{"automated": nil}}})) {
		t.Fatalf("auto-sync off patch %v", got)
	}

	// Busy and policy guards
	current = with(map[string]any{"operation": map[string]any{"sync": map[string]any{}}})
	if r := post(map[string]any{"action": "sync", "options": map[string]any{}}); r.Status != 409 {
		t.Fatalf("busy sync %d", r.Status)
	}
	current = with(map[string]any{"spec": map[string]any{"project": "default", "syncPolicy": map[string]any{"automated": map[string]any{"prune": true}}}})
	if r := post(map[string]any{"action": "rollback", "id": 3}); r.Status != 409 {
		t.Fatalf("auto-sync rollback %d", r.Status)
	}
	if r := post(map[string]any{"action": "terminate"}); r.Status != 409 {
		t.Fatalf("idle terminate %d", r.Status)
	}
	current = with(map[string]any{"status": map[string]any{"operationState": map[string]any{"phase": "Running"}}})
	post(map[string]any{"action": "terminate"})
	if got := argoPatchOf(t, f.Last()); !reflect.DeepEqual(got, argoNorm(t, map[string]any{"metadata": map[string]any{"resourceVersion": "42"}, "status": map[string]any{"operationState": map[string]any{"phase": "Terminating"}}})) {
		t.Fatalf("terminate %v", got)
	}

	// Delete: the finalizer decides cascading; other finalizers are kept.
	current = app
	for _, c := range []struct {
		cascade    string
		finalizers []any
	}{
		{"foreground", []any{"example.com/keep", "resources-finalizer.argocd.argoproj.io"}},
		{"background", []any{"example.com/keep", "resources-finalizer.argocd.argoproj.io/background"}},
		{"none", []any{"example.com/keep"}},
	} {
		if r := post(map[string]any{"action": "delete", "cascade": c.cascade}); r.Status != 200 {
			t.Fatalf("delete %s %d", c.cascade, r.Status)
		}
		cmds := f.Commands()
		patch := cmds[len(cmds)-2]
		if got := argoPatchOf(t, patch); !reflect.DeepEqual(got, argoNorm(t, map[string]any{"metadata": map[string]any{"resourceVersion": "42", "finalizers": c.finalizers}})) {
			t.Fatalf("delete %s patch %v", c.cascade, got)
		}
		if got := f.Last().Args; !reflect.DeepEqual(got, want("delete", "applications.argoproj.io", "web", "--wait=false")) {
			t.Fatalf("delete args %v", got)
		}
	}
	if r := post(map[string]any{"action": "delete", "cascade": "orphan"}); r.Status != 400 {
		t.Fatalf("bad cascade %d", r.Status)
	}
	if r := post(map[string]any{"action": "restart"}); r.Status != 400 {
		t.Fatalf("bad action %d", r.Status)
	}
	if r := f.Post("/api/argocd", map[string]any{"context": "dev", "namespace": "argocd", "name": "-web", "action": "refresh"}); r.Status != 400 {
		t.Fatalf("bad name %d", r.Status)
	}
	if r := post(map[string]any{"namespace": "*", "action": "refresh"}); r.Status != 400 {
		t.Fatalf("wildcard namespace %d", r.Status)
	}
	if r := f.Get("/api/argocd"); r.Status != 404 {
		t.Fatalf("GET %d", r.Status)
	}
}

// The Argo CD controller takes sync options and the retry policy from the operation it runs, never from
// the application, so whoever writes an operation copies them in. One without them applied client-side,
// or reset the replicas an autoscaler owns, for an application that declares ServerSideApply or
// RespectIgnoreDifferences.
func TestArgoCDOperationsCarryTheApplicationsOwnSyncPolicy(t *testing.T) {
	retry := map[string]any{"limit": 3, "backoff": map[string]any{"duration": "10s", "factor": 3, "maxDuration": "10m"}}
	source := map[string]any{"repoURL": "https://git.example/apps.git", "path": "web"}
	app := map[string]any{
		"metadata": map[string]any{"name": "web", "namespace": "argocd", "resourceVersion": "42"},
		"spec": map[string]any{"source": source, "syncPolicy": map[string]any{"retry": retry,
			"syncOptions": []any{"ServerSideApply=true", "SkipDryRunOnMissingResource=true", "RespectIgnoreDifferences=true", "PrunePropagationPolicy=background"}}},
		"status": map[string]any{"history": []any{map[string]any{"id": 3, "revision": "abc123", "source": source}}},
	}
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		if slices.Contains(args, "get") {
			return servertest.Out(app, 0)
		}
		return servertest.Out("done", 0)
	})
	operation := func(body map[string]any) map[string]any {
		t.Helper()
		body["context"], body["namespace"], body["name"] = "dev", "argocd", "web"
		if r := f.Post("/api/argocd", body); r.Status != 200 {
			t.Fatalf("%d %s", r.Status, r.Raw)
		}
		return argoPatchOf(t, f.Last()).(map[string]any)["operation"].(map[string]any)
	}
	own := []any{"ServerSideApply=true", "SkipDryRunOnMissingResource=true", "RespectIgnoreDifferences=true", "PrunePropagationPolicy=background"}
	for name, c := range map[string]struct {
		options   map[string]any
		sync      []any
		wantRetry any
	}{
		"nothing asked":              {nil, own, retry},
		"only a prune":               {map[string]any{"prune": true}, own, retry},
		"an option added":            {map[string]any{"createNamespace": true}, append(append([]any{}, own...), "CreateNamespace=true"), retry},
		"options turned off":         {map[string]any{"serverSideApply": false, "respectIgnoreDifferences": true, "replace": false, "prunePropagationPolicy": "", "retry": false}, []any{"SkipDryRunOnMissingResource=true", "RespectIgnoreDifferences=true"}, nil},
		"another propagation policy": {map[string]any{"prunePropagationPolicy": "orphan", "retry": true}, []any{"ServerSideApply=true", "SkipDryRunOnMissingResource=true", "RespectIgnoreDifferences=true", "PrunePropagationPolicy=orphan"}, retry},
		"another retry limit":        {map[string]any{"retry": true, "retryLimit": 7}, own, map[string]any{"limit": 7, "backoff": retry["backoff"]}},
	} {
		op := operation(map[string]any{"action": "sync", "options": c.options})
		if got := op["sync"].(map[string]any)["syncOptions"]; !reflect.DeepEqual(got, argoNorm(t, c.sync)) {
			t.Errorf("%s: sync options %v, want %v", name, got, c.sync)
		}
		if got := op["retry"]; !reflect.DeepEqual(got, argoNorm(t, c.wantRetry)) {
			t.Errorf("%s: retry %v, want %v", name, got, c.wantRetry)
		}
	}
	// Argo CD's own rollback applies the old revision without its hooks: a PreSync migration of an old
	// version must not run again.
	sync := operation(map[string]any{"action": "rollback", "id": 3})["sync"].(map[string]any)
	if !reflect.DeepEqual(sync["syncOptions"], argoNorm(t, own)) || !reflect.DeepEqual(sync["syncStrategy"], map[string]any{"apply": map[string]any{}}) {
		t.Errorf("rollback %v", sync)
	}
}

// mergePatch applies a JSON merge patch (RFC 7386), as the API server does.
func mergePatch(target, patch any) any {
	changes, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out := map[string]any{}
	if current, ok := target.(map[string]any); ok {
		for k, v := range current {
			out[k] = v
		}
	}
	for k, v := range changes {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = mergePatch(out[k], v)
		}
	}
	return out
}

// A merge patch leaves alone what it does not name: an "Allow empty" that was unticked stayed on, and so
// did an `enabled: false` (Argo CD 3.1 and later) when auto-sync was turned on.
func TestArgoCDSavedSyncPolicyIsTheOneInTheDialog(t *testing.T) {
	live := map[string]any{"syncOptions": []any{"CreateNamespace=true"}, "automated": map[string]any{"enabled": false, "allowEmpty": true, "prune": true}}
	app := map[string]any{"metadata": map[string]any{"name": "web", "namespace": "argocd", "resourceVersion": "42"}, "spec": map[string]any{"syncPolicy": live},
		"status": map[string]any{"history": []any{map[string]any{"id": 3, "revision": "abc123"}}}}
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		if slices.Contains(args, "get") {
			return servertest.Out(app, 0)
		}
		return servertest.Out("done", 0)
	})
	post := func(body map[string]any) servertest.Response {
		body["context"], body["namespace"], body["name"] = "dev", "argocd", "web"
		return f.Post("/api/argocd", body)
	}
	for name, c := range map[string]struct{ dialog, automated map[string]any }{
		"on, allow empty unticked": {map[string]any{"enabled": true, "prune": true, "selfHeal": true, "allowEmpty": false}, map[string]any{"prune": true, "selfHeal": true}},
		"on, allow empty ticked":   {map[string]any{"enabled": true, "prune": false, "selfHeal": false, "allowEmpty": true}, map[string]any{"prune": false, "selfHeal": false, "allowEmpty": true}},
		"off":                      {map[string]any{"enabled": false, "prune": true, "allowEmpty": true}, nil},
	} {
		c.dialog["action"] = "auto-sync"
		if r := post(c.dialog); r.Status != 200 {
			t.Fatalf("%s: %d %s", name, r.Status, r.Raw)
		}
		saved := mergePatch(argoNorm(t, app["spec"]), argoPatchOf(t, f.Last()).(map[string]any)["spec"]).(map[string]any)["syncPolicy"].(map[string]any)
		want := map[string]any{"syncOptions": []any{"CreateNamespace=true"}}
		if c.automated != nil {
			want["automated"] = c.automated
		}
		if !reflect.DeepEqual(saved, want) {
			t.Errorf("%s: saved %v, want %v", name, saved, want)
		}
	}
	// `enabled: false` is off, so a rollback may run.
	if r := post(map[string]any{"action": "rollback", "id": 3}); r.Status != 200 {
		t.Errorf("rollback with automated.enabled false: %d %s", r.Status, r.Raw)
	}
	live["automated"] = map[string]any{"enabled": true}
	if r := post(map[string]any{"action": "rollback", "id": 3}); r.Status != 409 {
		t.Errorf("rollback with automated.enabled true: %d", r.Status)
	}
}

// Every kubectl call an Argo CD action makes names the request's cluster first and exactly once, and
// a name or namespace that starts like a flag is refused before kubectl runs.
func TestArgoCDContextIsAlwaysExplicit(t *testing.T) {
	app := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
		"metadata":  map[string]any{"name": "web", "namespace": "argocd", "resourceVersion": "42"},
		"spec":      map[string]any{"project": "default", "source": map[string]any{"repoURL": "https://git.example/apps.git", "path": "web"}},
		"status":    map[string]any{"history": []any{map[string]any{"id": 3, "revision": "abc123"}}, "operationState": map[string]any{"phase": "Running"}},
		"operation": map[string]any{"sync": map[string]any{}},
	}
	x := servertest.New(t, func(c servertest.Call) server.Result {
		if slices.Contains(c.Args, "get") {
			return servertest.Out(app, 0)
		}
		return server.Result{Stdout: "ok"}
	})
	const ctx = "prod eu --kubeconfig=/tmp/other"
	for _, body := range []map[string]any{
		{"action": "refresh"}, {"action": "hard-refresh"}, {"action": "sync"}, {"action": "rollback", "id": 3},
		{"action": "terminate"}, {"action": "auto-sync", "enabled": true, "prune": true}, {"action": "delete", "cascade": "foreground"},
	} {
		body["context"], body["namespace"], body["name"] = ctx, "argocd", "web"
		before := len(x.Commands())
		x.Post("/api/argocd", body)
		calls := x.Commands()[before:]
		if len(calls) == 0 {
			t.Errorf("%v ran nothing", body["action"])
		}
		for _, c := range calls {
			contexts := 0
			for _, a := range c.Args {
				if strings.HasPrefix(a, "--context") {
					contexts++
				}
				if strings.HasPrefix(a, "--kubeconfig") || strings.HasPrefix(a, "--server") || strings.HasPrefix(a, "--token") {
					t.Errorf("%v: %q", body["action"], a)
				}
			}
			if contexts != 1 || c.Args[0] != "--context="+ctx {
				t.Errorf("%v: cluster not named first and once: %v", body["action"], c.Args)
			}
		}
	}
	before := len(x.Commands())
	for name, body := range map[string]map[string]any{
		"flag as name":      {"action": "refresh", "context": "dev", "namespace": "argocd", "name": "--all"},
		"flag as namespace": {"action": "refresh", "context": "dev", "namespace": "--all-namespaces", "name": "web"},
		"no context":        {"action": "refresh", "namespace": "argocd", "name": "web"},
		"unknown action":    {"action": "exec", "context": "dev", "namespace": "argocd", "name": "web"},
	} {
		if r := x.Post("/api/argocd", body); r.Status != 400 {
			t.Errorf("%s: status %d %s", name, r.Status, r.Raw)
		}
	}
	if got := x.Commands()[before:]; len(got) != 0 {
		t.Fatalf("kubectl ran for a refused request: %v", got)
	}
}
