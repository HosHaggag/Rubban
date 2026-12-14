package livetest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func do(t *testing.T, s *Server, method, path, ctype, body string) (int, Object) {
	t.Helper()
	req, err := http.NewRequest(method, s.BaseURL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out Object
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestWritesChangeTheStoreAndDryRunsDoNot(t *testing.T) {
	s := New()
	defer s.Close()
	const cm = "/api/v1/namespaces/default/configmaps"
	if code, _ := do(t, s, "POST", cm, "application/json", `{"metadata":{"name":"a"},"data":{"k":"1"}}`); code != 201 {
		t.Fatalf("create = %d", code)
	}
	if code, body := do(t, s, "POST", cm, "application/json", `{"metadata":{"name":"a"}}`); code != 409 || body["reason"] != "AlreadyExists" {
		t.Fatalf("create again = %d %v", code, body)
	}
	if code, _ := do(t, s, "PATCH", cm+"/a?dryRun=All", "application/merge-patch+json", `{"data":{"k":"2"}}`); code != 200 {
		t.Fatalf("dry-run patch = %d", code)
	}
	if _, got := getJSON(t, s, cm+"/a"); got["data"].(Object)["k"] != "1" {
		t.Fatalf("a dry run changed the object: %v", got["data"])
	}
	code, got := do(t, s, "PATCH", cm+"/a", "application/merge-patch+json", `{"data":{"k":null,"n":"3"}}`)
	if code != 200 || got["data"].(Object)["n"] != "3" || got["data"].(Object)["k"] != nil {
		t.Fatalf("merge patch = %d %v", code, got["data"])
	}
	if code, _ := do(t, s, "PATCH", cm+"/missing", "application/merge-patch+json", `{}`); code != 404 {
		t.Fatalf("patch of a missing object = %d", code)
	}
	if code, _ := do(t, s, "DELETE", cm+"/a", "", ""); code != 200 {
		t.Fatalf("delete = %d", code)
	}
	if code, _ := getJSON(t, s, cm+"/a"); code != 404 {
		t.Fatalf("after delete get = %d", code)
	}
	s.mu.Lock()
	last := s.history[len(s.history)-1]
	s.mu.Unlock()
	if last.Type != "DELETED" {
		t.Fatalf("last event %s, want DELETED", last.Type)
	}
	if code, _ := do(t, s, "OPTIONS", cm, "", ""); code != 405 {
		t.Fatalf("OPTIONS = %d", code)
	}
}

func TestStrategicMergeMergesContainersByNameAndApplyCreates(t *testing.T) {
	s := New()
	defer s.Close()
	const deploy = "/apis/apps/v1/namespaces/shop/deployments"
	do(t, s, "POST", deploy, "application/json", `{"metadata":{"name":"web"},"spec":{"replicas":2,"template":{"spec":{"containers":[
		{"name":"app","image":"app:1"},{"name":"proxy","image":"proxy:1"}]}}}}`)
	code, got := do(t, s, "PATCH", deploy+"/web", "application/strategic-merge-patch+json",
		`{"$setElementOrder/containers":[{"name":"app"},{"name":"proxy"}],"spec":{"template":{"spec":{"containers":[{"name":"app","image":"app:2"}]}}}}`)
	if code != 200 {
		t.Fatalf("patch = %d %v", code, got)
	}
	containers := got["spec"].(Object)["template"].(Object)["spec"].(Object)["containers"].([]any)
	if len(containers) != 2 || containers[0].(Object)["image"] != "app:2" || containers[1].(Object)["image"] != "proxy:1" {
		t.Fatalf("containers = %v", containers)
	}
	if _, ok := got["$setElementOrder/containers"]; ok {
		t.Fatal("a directive was stored")
	}
	if got["apiVersion"] != "apps/v1" || got["kind"] != "Deployment" {
		t.Fatalf("apiVersion/kind = %v %v", got["apiVersion"], got["kind"])
	}
	// Server-side apply sends YAML and creates what is missing.
	code, got = do(t, s, "PATCH", deploy+"/api?fieldManager=x", "application/apply-patch+yaml", "metadata:\n  name: api\nspec:\n  replicas: 3\n")
	if code != 201 || got["spec"].(Object)["replicas"] != float64(3) {
		t.Fatalf("apply create = %d %v", code, got)
	}
	if code, _ := do(t, s, "PUT", deploy+"/api", "application/json", `{"metadata":{"name":"other"}}`); code != 400 {
		t.Fatalf("PUT with another name = %d, want 400", code)
	}
}

func TestOpenAPIDeclaresServerSideFieldValidation(t *testing.T) {
	s := New()
	defer s.Close()
	_, index := getJSON(t, s, "/openapi/v3")
	paths := index["paths"].(Object)
	if paths["api/v1"] == nil || paths["apis/apps/v1"] == nil {
		t.Fatalf("index = %v", paths)
	}
	_, doc := getJSON(t, s, "/openapi/v3/apis/apps/v1")
	op := doc["paths"].(Object)["/apis/apps/v1/namespaces/{namespace}/deployments/{name}"].(Object)["patch"].(Object)
	if op["x-kubernetes-group-version-kind"].(Object)["kind"] != "Deployment" || !strings.Contains(mustJSON(op["parameters"]), "fieldValidation") {
		t.Fatalf("patch op = %v", op)
	}
	if code, _ := getJSON(t, s, "/openapi/v3/apis/nope/v1"); code != 404 {
		t.Fatalf("unknown group version = %d", code)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestScaleSubresource(t *testing.T) {
	s := New()
	defer s.Close()
	const deploy = "/apis/apps/v1/namespaces/shop/deployments"
	do(t, s, "POST", deploy, "application/json", `{"metadata":{"name":"web"},"spec":{"replicas":3},"status":{"replicas":3}}`)
	if code, sc := getJSON(t, s, deploy+"/web/scale"); code != 200 || sc["spec"].(Object)["replicas"] != float64(3) {
		t.Fatalf("GET scale = %d %v", code, sc)
	}
	if code, _ := do(t, s, "PATCH", deploy+"/web/scale", "application/merge-patch+json", `{"spec":{"replicas":0}}`); code != 200 {
		t.Fatalf("PATCH scale = %d", code)
	}
	if _, d := getJSON(t, s, deploy+"/web"); d["spec"].(Object)["replicas"] != float64(0) {
		t.Fatalf("replicas after scale = %v", d["spec"])
	}
	if code, _ := getJSON(t, s, deploy+"/nope/scale"); code != 404 {
		t.Fatalf("scale of a missing deployment = %d", code)
	}
}
