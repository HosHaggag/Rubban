package server

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const updateDiff = `diff -u -N /tmp/LIVE-123/apps.v1.Deployment.apps.api /tmp/MERGED-123/apps.v1.Deployment.apps.api
--- /tmp/LIVE-123/apps.v1.Deployment.apps.api	2026-01-01 10:00:00.000000000 +0000
+++ /tmp/MERGED-123/apps.v1.Deployment.apps.api	2026-01-01 10:00:00.000000000 +0000
@@ -40,7 +40,7 @@
       containers:
-      - image: api:1.0
+      - image: api:1.1
diff -u -N /tmp/LIVE-123/v1.ConfigMap.apps.settings /tmp/MERGED-123/v1.ConfigMap.apps.settings
--- /tmp/LIVE-123/v1.ConfigMap.apps.settings	1970-01-01 00:00:00.000000000 +0000
+++ /tmp/MERGED-123/v1.ConfigMap.apps.settings	2026-01-01 10:00:00.000000000 +0000
@@ -0,0 +1,8 @@
+apiVersion: v1
`

const twoObjects = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: apps}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: settings, namespace: apps}
`

func previewHandler(diff string, diffCode int, diffErr string, dryRun Result) func([]string, RunOptions) Result {
	return func(args []string, _ RunOptions) Result {
		for _, a := range args {
			switch a {
			case "diff":
				return Result{Stdout: diff, Stderr: diffErr, Code: diffCode}
			case "--dry-run=server":
				return dryRun
			}
		}
		return Result{Stderr: "unexpected " + strings.Join(args, " "), Code: 1}
	}
}

func TestApplyPreviewRunsDiffAndServerDryRunAndParsesTheAnswer(t *testing.T) {
	list := map[string]any{"kind": "List", "items": []any{
		map[string]any{"kind": "Deployment", "metadata": map[string]any{"name": "api", "namespace": "apps"}},
		map[string]any{"kind": "ConfigMap", "metadata": map[string]any{"name": "settings", "namespace": "apps"}},
	}}
	dry := out(list, 0)
	dry.Stderr = "Warning: spec.template.spec.containers[0]: deprecated\nWarning: spec.template.spec.containers[0]: deprecated\n"
	f := newFixture(t, previewHandler(updateDiff, 1, "Warning: policy/v1beta1 PodSecurityPolicy is deprecated\n", dry))
	res := f.post("/api/apply/preview", map[string]any{"context": "dev", "namespace": "apps", "yaml": twoObjects})
	if res.Status != 200 || res.Value["error"] != "" || res.Value["changed"] != true || res.Value["diff"] != updateDiff {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if len(f.calls) != 2 ||
		!reflect.DeepEqual(f.calls[0].Args, []string{"--context=dev", "--namespace=apps", "diff", "--field-manager=rubban", "--filename=-"}) ||
		!reflect.DeepEqual(f.calls[0].Opts.AllowExit, []int{0, 1}) || f.calls[0].Opts.Input != twoObjects ||
		!reflect.DeepEqual(f.calls[1].Args, []string{"--context=dev", "--namespace=apps", "apply", "--dry-run=server", "--field-manager=rubban", "--output=json", "--filename=-"}) {
		t.Fatalf("calls %+v", f.calls)
	}
	want := []any{
		map[string]any{"kind": "Deployment", "namespace": "apps", "name": "api", "created": false, "changed": true},
		map[string]any{"kind": "ConfigMap", "namespace": "apps", "name": "settings", "created": true, "changed": true},
	}
	if !reflect.DeepEqual(res.Value["objects"], want) {
		t.Fatalf("objects %v", res.Value["objects"])
	}
	wantWarnings := []any{"Warning: policy/v1beta1 PodSecurityPolicy is deprecated", "Warning: spec.template.spec.containers[0]: deprecated"}
	if !reflect.DeepEqual(res.Value["warnings"], wantWarnings) {
		t.Fatalf("warnings %v", res.Value["warnings"])
	}
	if res.Value["previewHash"] != manifestHash("dev", "apps", twoObjects) {
		t.Fatalf("hash %v", res.Value["previewHash"])
	}
}

func TestApplyPreviewSingleObjectWithoutChanges(t *testing.T) {
	one := out(map[string]any{"kind": "ConfigMap", "metadata": map[string]any{"name": "example"}}, 0)
	f := newFixture(t, previewHandler("", 0, "", one))
	res := f.post("/api/apply/preview", map[string]any{"context": "dev", "yaml": manifest})
	want := []any{map[string]any{"kind": "ConfigMap", "name": "example", "created": false, "changed": false}}
	if res.Value["changed"] != false || res.Value["diff"] != "" || !reflect.DeepEqual(res.Value["objects"], want) || res.Value["previewHash"] == nil {
		t.Fatalf("%v", res.Value)
	}
	if !reflect.DeepEqual(f.calls[0].Args, []string{"--context=dev", "diff", "--field-manager=rubban", "--filename=-"}) {
		t.Fatalf("no namespace flag without a namespace: %v", f.calls[0].Args)
	}
}

func TestApplyPreviewReportsAdmissionFailuresInTheBodyWithoutAHash(t *testing.T) {
	denied := Result{Stderr: "Warning: something old\nError from server (Forbidden): admission webhook \"policy.example.com\" denied the request: replicas must be <= 5\n", Code: 1}
	f := newFixture(t, previewHandler("- a\n+ b\n", 1, "", denied))
	res := f.post("/api/apply/preview", map[string]any{"context": "dev", "namespace": "apps", "yaml": manifest})
	if res.Status != 200 || !strings.Contains(res.Value["error"].(string), "replicas must be <= 5") || strings.Contains(res.Value["error"].(string), "Warning:") {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if res.Value["previewHash"] != nil || res.Value["diff"] != "- a\n+ b\n" {
		t.Fatalf("a failed review must not be appliable: %v", res.Value)
	}
	if !reflect.DeepEqual(res.Value["warnings"], []any{"Warning: something old"}) {
		t.Fatalf("warnings %v", res.Value["warnings"])
	}

	// kubectl diff itself failing (exit 2) is reported the same way, and the dry-run is not attempted.
	f = newFixture(t, previewHandler("", 2, "error: the server doesn't have a resource type \"Foo\"\n", Result{}))
	res = f.post("/api/apply/preview", map[string]any{"context": "dev", "yaml": manifest})
	if res.Status != 200 || !strings.Contains(res.Value["error"].(string), "doesn't have a resource type") || len(f.calls) != 1 {
		t.Fatalf("%d %v calls=%d", res.Status, res.Value, len(f.calls))
	}
}

func TestApplyPreviewKeepsCredentialFailuresAsErrorsAndValidatesInput(t *testing.T) {
	f := newFixture(t, previewHandler("", 1, "", Result{}))
	f.b.runner = func(_ context.Context, _ string, _ []string, _ RunOptions) (Result, error) {
		return Result{Stderr: "Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1", Code: 1}, nil
	}
	res := f.post("/api/apply/preview", map[string]any{"context": "dev", "yaml": manifest})
	if res.Status != 502 || res.Value["code"] != "credentials" {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	g := newFixture(t, nil)
	for name, body := range map[string]map[string]any{
		"bad yaml":   {"context": "dev", "yaml": "kind: ["},
		"no object":  {"context": "dev", "yaml": "hello: world"},
		"no context": {"yaml": manifest},
		"bad ns":     {"context": "dev", "namespace": "Bad NS", "yaml": manifest},
	} {
		if res := g.post("/api/apply/preview", body); res.Status != 400 {
			t.Errorf("%s: %d", name, res.Status)
		}
	}
	if len(g.calls) != 0 {
		t.Fatal("nothing may run for invalid input")
	}
}

func TestApplyRefusesAManifestThatChangedSinceThePreview(t *testing.T) {
	f := newFixture(t, nil)
	reviewed := manifest
	edited := strings.Replace(manifest, "hello", "goodbye", 1)
	body := map[string]any{"context": "dev", "namespace": "apps", "yaml": edited, "previewHash": manifestHash("dev", "apps", reviewed)}
	if res := f.post("/api/apply", body); res.Status != 409 || res.Value["error"] != "The manifest changed since the preview" {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if res := f.post("/api/apply", map[string]any{"context": "dev", "namespace": "apps", "yaml": edited}); res.Status != 400 {
		t.Fatalf("missing hash: %d", res.Status)
	}
	if len(f.calls) != 0 {
		t.Fatal("a stale or unreviewed manifest must never reach kubectl")
	}
	body["yaml"] = reviewed
	if res := f.post("/api/apply", body); res.Status != 200 || !contains(f.last().Args, "--field-manager=rubban") || contains(f.last().Args, "--force-conflicts") {
		t.Fatalf("%d %v", res.Status, f.calls)
	}
}

func TestCreatedFilesReadsKubectlDiffHeaders(t *testing.T) {
	got := createdFiles(updateDiff)
	want := map[string]bool{"apps.v1.Deployment.apps.api": false, "v1.ConfigMap.apps.settings": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	cluster := createdFiles("diff -u -N /tmp/LIVE-1/rbac.authorization.k8s.io.v1.ClusterRole.reader /tmp/MERGED-1/rbac.authorization.k8s.io.v1.ClusterRole.reader\n--- a\n+++ b\n@@ -0,0 +1,3 @@\n")
	if !cluster["rbac.authorization.k8s.io.v1.ClusterRole.reader"] {
		t.Fatalf("%v", cluster)
	}
	objects := previewObjects(map[string]any{"kind": "ClusterRole", "metadata": map[string]any{"name": "reader"}}, "diff -u -N /tmp/L/rbac.authorization.k8s.io.v1.ClusterRole.reader /tmp/M/rbac.authorization.k8s.io.v1.ClusterRole.reader\n@@ -0,0 +1,3 @@\n")
	if len(objects) != 1 || !objects[0].Created {
		t.Fatalf("%+v", objects)
	}
}

func TestApplyPreviewHashIsBoundToTheClusterAndNamespace(t *testing.T) {
	f := newFixture(t, nil)
	hash := manifestHash("dev", "apps", manifest)
	for name, body := range map[string]map[string]any{
		"another cluster":   {"context": "prod", "namespace": "apps", "yaml": manifest, "previewHash": hash},
		"another namespace": {"context": "dev", "namespace": "other", "yaml": manifest, "previewHash": hash},
		"no namespace":      {"context": "dev", "yaml": manifest, "previewHash": hash},
	} {
		if res := f.post("/api/apply", body); res.Status != 409 {
			t.Errorf("%s: %d", name, res.Status)
		}
	}
	if len(f.calls) != 0 {
		t.Fatal("a review of one target must not unlock another")
	}
}

func TestApplyPreviewExplainsANamespaceMismatchInRubbanTerms(t *testing.T) {
	// kubectl's advice is a flag the user cannot pass here; the review says what to change instead.
	stderr := "error: the namespace from the provided object \"ns-07\" does not match the namespace \"ns-00\". You must pass '--namespace=ns-07' to perform this operation.\n"
	for _, handler := range []func([]string, RunOptions) Result{
		previewHandler("", 2, stderr, Result{}),                    // kubectl diff refuses it
		previewHandler("", 0, "", Result{Stderr: stderr, Code: 1}), // or the server-side dry run
	} {
		f := newFixture(t, handler)
		res := f.post("/api/apply/preview", map[string]any{"context": "dev", "namespace": "ns-00", "yaml": manifest})
		text, _ := res.Value["error"].(string)
		if res.Status != 200 || strings.Contains(text, "--namespace") {
			t.Fatalf("%d %q", res.Status, text)
		}
		for _, want := range []string{"ns-07", "ns-00", "metadata.namespace"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%q lacks %q", text, want)
			}
		}
	}
}

// A Deployment that moved since its last kubectl apply: another image, more replicas.
func movedDeployment(cpu string) map[string]any {
	return map[string]any{"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "api", "namespace": "apps", "managedFields": []any{map[string]any{"manager": "kubectl-set", "time": cpu}},
			"annotations": map[string]any{"kubectl.kubernetes.io/last-applied-configuration": `{"spec":{"replicas":2}}`}},
		"spec": map[string]any{"replicas": 5, "template": map[string]any{"spec": map[string]any{"containers": []any{
			map[string]any{"name": "app", "image": "api:9.9.9", "resources": map[string]any{"requests": map[string]any{"cpu": cpu}}}}}}}}
}

var cpuPatch = map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{
	map[string]any{"name": "app", "resources": map[string]any{"requests": map[string]any{"cpu": "150m"}}}}}}}}

const cpuPatchArg = `--patch={"spec":{"template":{"spec":{"containers":[{"name":"app","resources":{"requests":{"cpu":"150m"}}}]}}}}`

func cpuPatchBody(extra map[string]any) map[string]any {
	body := map[string]any{"context": "dev", "namespace": "apps", "resource": "deployments", "name": "api", "type": "strategic", "patch": cpuPatch}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func TestPatchPreviewShowsTheObjectBeforeAndAfterAServerDryRun(t *testing.T) {
	f := newFixture(t, func(args []string, _ RunOptions) Result {
		if contains(args, "--dry-run=server") {
			dry := out(movedDeployment("150m"), 0)
			dry.Stderr = "Warning: spec.template: something deprecated\n"
			return dry
		}
		return out(movedDeployment("100m"), 0)
	})
	res := f.post("/api/patch/preview", cpuPatchBody(nil))
	if res.Status != 200 || res.Value["error"] != "" || res.Value["changed"] != true {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if len(f.calls) != 2 ||
		!reflect.DeepEqual(f.calls[0].Args, []string{"--context=dev", "--namespace=apps", "get", "deployments", "api", "--output=json"}) ||
		!reflect.DeepEqual(f.calls[1].Args, []string{"--context=dev", "--namespace=apps", "patch", "deployments", "api", "--type=strategic", cpuPatchArg, "--dry-run=server", "--field-manager=rubban", "--output=json"}) {
		t.Fatalf("calls %+v", f.calls)
	}
	before, after := res.Value["before"].(string), res.Value["after"].(string)
	if strings.Replace(before, "cpu: 100m", "cpu: 150m", 1) != after || !strings.Contains(before, "replicas: 5") || !strings.Contains(before, "image: api:9.9.9") {
		t.Fatalf("the review must differ in the patched field only:\n%s\n---\n%s", before, after)
	}
	if !reflect.DeepEqual(res.Value["objects"], []any{map[string]any{"kind": "Deployment", "namespace": "apps", "name": "api", "created": false, "changed": true}}) ||
		!reflect.DeepEqual(res.Value["warnings"], []any{"Warning: spec.template: something deprecated"}) {
		t.Fatalf("%v %v", res.Value["objects"], res.Value["warnings"])
	}
	// The review unlocks exactly this patch of this object in this cluster and namespace.
	hash := res.Value["previewHash"]
	for name, extra := range map[string]map[string]any{
		"another cluster": {"context": "prod"}, "another namespace": {"namespace": "other"}, "another object": {"name": "web"},
		"another patch": {"patch": map[string]any{"spec": map[string]any{"replicas": 2}}}, "another type": {"type": "merge"},
	} {
		extra["previewHash"] = hash
		if res := f.post("/api/patch", cpuPatchBody(extra)); res.Status != 409 {
			t.Errorf("%s: %d", name, res.Status)
		}
	}
	if len(f.calls) != 2 {
		t.Fatal("a patch that was not reviewed must not reach kubectl")
	}
	if res := f.post("/api/patch", cpuPatchBody(map[string]any{"previewHash": hash})); res.Status != 200 ||
		!reflect.DeepEqual(f.last().Args, []string{"--context=dev", "--namespace=apps", "patch", "deployments", "api", "--type=strategic", cpuPatchArg, "--field-manager=rubban"}) {
		t.Fatalf("%d %v", res.Status, f.last().Args)
	}
}

// The object is read before the dry run, and its status moves in between while a rollout runs: that is
// no part of the change.
func TestPatchPreviewLeavesOutWhatMovesByItself(t *testing.T) {
	moving := func(cpu string, step int) map[string]any {
		object := movedDeployment(cpu)
		meta := object["metadata"].(map[string]any)
		meta["resourceVersion"], meta["generation"] = fmt.Sprint(2400+step), step
		object["status"] = map[string]any{"updatedReplicas": step, "observedGeneration": 3}
		return object
	}
	after := "150m"
	f := newFixture(t, func(args []string, _ RunOptions) Result {
		if contains(args, "--dry-run=server") {
			return out(moving(after, 5), 0)
		}
		return out(moving("100m", 4), 0)
	})
	res := f.post("/api/patch/preview", cpuPatchBody(nil))
	before, now := res.Value["before"].(string), res.Value["after"].(string)
	if res.Value["changed"] != true || strings.Replace(before, "cpu: 100m", "cpu: 150m", 1) != now {
		t.Fatalf("the review must differ in the patched field only:\n%s\n---\n%s", before, now)
	}
	after = "100m"
	if res := f.post("/api/patch/preview", cpuPatchBody(nil)); res.Value["changed"] != false {
		t.Fatalf("a patch that changes nothing is reported as a change:\n%s\n---\n%s", res.Value["before"], res.Value["after"])
	}
}

func TestPatchPreviewReportsARefusalInTheBodyWithoutAHash(t *testing.T) {
	f := newFixture(t, func(args []string, _ RunOptions) Result {
		if contains(args, "--dry-run=server") {
			return Result{Stderr: "Warning: something old\nError from server (Forbidden): admission webhook \"policy.example.com\" denied the request: cpu must be <= 100m\n", Code: 1}
		}
		return out(movedDeployment("100m"), 0)
	})
	res := f.post("/api/patch/preview", cpuPatchBody(nil))
	if res.Status != 200 || !strings.Contains(res.Value["error"].(string), "cpu must be <= 100m") || strings.Contains(res.Value["error"].(string), "Warning:") || res.Value["previewHash"] != nil {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if !reflect.DeepEqual(res.Value["warnings"], []any{"Warning: something old"}) {
		t.Fatalf("warnings %v", res.Value["warnings"])
	}
	if res := f.post("/api/patch/preview", cpuPatchBody(map[string]any{"patch": "x"})); res.Status != 400 || len(f.calls) != 2 {
		t.Fatalf("an invalid patch: %d, %d calls", res.Status, len(f.calls))
	}
}

func TestPatchPreviewOfASecretHoldsNoValues(t *testing.T) {
	secret := map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "s", "namespace": "apps"}, "data": map[string]any{"password": "aHVudGVyMg=="}}
	f := newFixture(t, func([]string, RunOptions) Result { return out(secret, 0) })
	res := f.post("/api/patch/preview", map[string]any{"context": "dev", "namespace": "apps", "resource": "secrets", "name": "s", "patch": map[string]any{"data": map[string]any{"password": "aHVudGVyMw=="}}})
	if res.Status != 200 || strings.Contains(string(res.Raw), "aHVudGVy") || !strings.Contains(res.Value["before"].(string), "password") {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
}
