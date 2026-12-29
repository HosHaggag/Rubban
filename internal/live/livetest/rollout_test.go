package livetest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"
	"time"
)

// A restart rolls the pods onto a new ReplicaSet with the next revision; kubectl rollout undo (a JSON
// patch of the template) brings the old ReplicaSet back as the newest revision; a scale rolls nothing.
func TestDeploymentControllerRollsOutAndBack(t *testing.T) {
	defer SetRolloutStep(SetRolloutStep(20 * time.Millisecond))
	s := New()
	defer s.Close()
	SeedPods(s, 40, 2)
	SeedCluster(s, time.Now())
	const dep = "/apis/apps/v1/namespaces/ns-00/deployments/app-0"
	sets := func() map[string]int {
		out := map[string]int{}
		for _, o := range listAll(t, s, "/apis/apps/v1/namespaces/ns-00/replicasets") {
			if ownedBy(o.(Object), "Deployment", "app-0") {
				out[nameOf(o.(Object))] = revisionOf(o.(Object))
			}
		}
		return out
	}
	pods := func() map[string]int {
		out := map[string]int{}
		for _, o := range listAll(t, s, "/api/v1/namespaces/ns-00/pods?labelSelector=app%3Dapp-0") {
			out[controllerOf(o.(Object))]++
		}
		return out
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 200 && !ok(); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		if !ok() {
			t.Fatalf("%s: sets %v, pods %v", what, sets(), pods())
		}
	}
	before := sets()
	if len(before) != 1 {
		t.Fatalf("seeded ReplicaSets of app-0 = %v, want one", before)
	}
	var first string
	for name := range before {
		first = name
	}
	_, d := getJSON(t, s, dep)
	replicas := intOr(d["spec"].(Object)["replicas"], 1)

	if code, _ := do(t, s, "PATCH", dep, "application/merge-patch+json", fmt.Sprintf(`{"spec":{"replicas":%d}}`, replicas)); code != 200 {
		t.Fatalf("scale patch = %d", code)
	}
	time.Sleep(100 * time.Millisecond)
	if got := sets(); len(got) != 1 {
		t.Fatalf("a scale created a ReplicaSet: %v", got)
	}

	if code, _ := do(t, s, "PATCH", dep, "application/strategic-merge-patch+json", `{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"2026-12-15T04:00:00Z"}}}}}`); code != 200 {
		t.Fatalf("restart patch = %d", code)
	}
	var second string
	waitFor("restart", func() bool {
		for name, rev := range sets() {
			if name != first && rev == before[first]+1 {
				second = name
			}
		}
		p := pods()
		return second != "" && p[second] == replicas && p[first] == 0
	})
	_, d = getJSON(t, s, dep)
	st := d["status"].(Object)
	if intOr(st["updatedReplicas"], -1) != replicas || revisionOf(d) != before[first]+1 || intOr(st["observedGeneration"], 0) != intOr(d["metadata"].(Object)["generation"], -1) {
		t.Fatalf("status after the restart: %v, revision %d", st, revisionOf(d))
	}

	// kubectl rollout undo --to-revision=<first>: a JSON patch with the old template.
	_, rs := getJSON(t, s, "/apis/apps/v1/namespaces/ns-00/replicasets/"+first)
	tmpl := rs["spec"].(Object)["template"].(Object)
	delete(tmpl["metadata"].(Object)["labels"].(Object), "pod-template-hash")
	body, _ := json.Marshal([]any{Object{"op": "replace", "path": "/spec/template", "value": tmpl}})
	if code, out := do(t, s, "PATCH", dep, "application/json-patch+json", string(body)); code != 200 {
		t.Fatalf("undo patch = %d %v", code, out)
	}
	waitFor("undo", func() bool {
		p := pods()
		return sets()[first] == before[first]+2 && p[first] == replicas && p[second] == 0
	})
}

func TestTemplateHashIsWrittenAsKubernetesWritesIt(t *testing.T) {
	seen := map[string]bool{}
	for i := range 200 {
		hash := templateHash(Object{"spec": Object{"containers": []any{Object{"name": "app", "image": fmt.Sprintf("app:%d", i)}}}})
		if !regexp.MustCompile(`^[4-9bcdf]{5,10}$`).MatchString(hash) {
			t.Fatalf("template %d: %q", i, hash)
		}
		seen[hash] = true
	}
	if len(seen) != 200 {
		t.Fatalf("%d different hashes for 200 templates", len(seen))
	}
}

func TestJSONPatchOps(t *testing.T) {
	doc := Object{"a": Object{"b": 1.0, "c": []any{Object{"d": "x"}}}}
	out, err := applyJSONPatch(doc, []byte(`[{"op":"test","path":"/a/b","value":1},{"op":"replace","path":"/a/b","value":2},{"op":"add","path":"/a/c/0/e","value":"y"},{"op":"remove","path":"/a/c/0/d"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(out); string(got) != `{"a":{"b":2,"c":[{"e":"y"}]}}` {
		t.Fatalf("patched = %s", got)
	}
	if doc["a"].(Object)["b"] != 1.0 {
		t.Fatal("the original was changed")
	}
	if _, err := applyJSONPatch(doc, []byte(`[{"op":"test","path":"/a/b","value":3}]`)); err == nil {
		t.Fatal("a failed test was accepted")
	}
}
