package livetest

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func getJSON(t *testing.T, s *Server, path string) (int, Object) {
	t.Helper()
	res, err := http.Get(s.BaseURL() + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out Object
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return res.StatusCode, out
}

// listAll follows continue tokens like a client.
func listAll(t *testing.T, s *Server, path string) []any {
	t.Helper()
	var items []any
	next := ""
	for {
		p := path
		if next != "" {
			sep := "?"
			if strings.Contains(p, "?") {
				sep = "&"
			}
			p += sep + "continue=" + next
		}
		code, body := getJSON(t, s, p)
		if code != 200 {
			t.Fatalf("%s: %d %v", p, code, body)
		}
		items = append(items, body["items"].([]any)...)
		next, _ = body["metadata"].(Object)["continue"].(string)
		if next == "" {
			return items
		}
	}
}

func discoveredResources(t *testing.T, s *Server) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	for _, root := range []string{"/api", "/apis"} {
		_, body := getJSON(t, s, root)
		for _, g := range body["items"].([]any) {
			group, _ := g.(Object)["metadata"].(Object)["name"].(string)
			for _, v := range g.(Object)["versions"].([]any) {
				for _, r := range v.(Object)["resources"].([]any) {
					found[group+"/"+r.(Object)["resource"].(string)] = true
				}
			}
		}
	}
	return found
}

func TestDefaultServerKeepsItsSmallDiscovery(t *testing.T) {
	s := New()
	defer s.Close()
	got := discoveredResources(t, s)
	if got["/nodes"] || got["batch/jobs"] || got["metrics.k8s.io/pods"] {
		t.Fatalf("a plain server must not grow kinds: %v", got)
	}
	if !got["/pods"] || !got["apps/deployments"] {
		t.Fatalf("missing built-in kinds: %v", got)
	}
	if code, _ := getJSON(t, s, "/api/v1/nodes"); code != 404 {
		t.Fatalf("nodes on a plain server = %d, want 404", code)
	}
}

func TestSeedClusterServesAWholeSmallCluster(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 120, 4)
	SeedCluster(s, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))

	got := discoveredResources(t, s)
	for _, want := range []string{"/nodes", "/services", "apps/replicasets", "batch/jobs", "batch/cronjobs", "networking.k8s.io/ingresses",
		"rbac.authorization.k8s.io/clusterroles", "storage.k8s.io/storageclasses", "apiextensions.k8s.io/customresourcedefinitions",
		"metrics.k8s.io/pods", "metrics.k8s.io/nodes", "/pods", "apps/deployments"} {
		if !got[want] {
			t.Errorf("discovery lacks %s", want)
		}
	}

	if n := len(listAll(t, s, "/api/v1/nodes")); n != 8 {
		t.Errorf("nodes = %d, want 8", n)
	}
	if n := len(listAll(t, s, "/api/v1/namespaces")); n != 6 { // ns-00..03, default, kube-system
		t.Errorf("namespaces = %d, want 6", n)
	}
	deployments := listAll(t, s, "/apis/apps/v1/deployments")
	if len(deployments) == 0 {
		t.Fatal("no deployments")
	}
	short := 0
	pods := 0
	for _, d := range deployments {
		spec := d.(Object)["spec"].(Object)
		status := d.(Object)["status"].(Object)
		pods += intOf(status["replicas"])
		if intOf(spec["replicas"]) > intOf(status["readyReplicas"]) {
			short++
		}
	}
	if pods != 120 {
		t.Errorf("deployments own %d pods, want all 120", pods)
	}
	if short == 0 {
		t.Error("no deployment below its replica count; the Problems page needs one")
	}
	// The ReplicaSets are the pods' owners.
	rs := listAll(t, s, "/apis/apps/v1/namespaces/ns-00/replicasets")
	if len(rs) == 0 || !strings.HasPrefix(rs[0].(Object)["metadata"].(Object)["uid"].(string), "rs-ns-00-") {
		t.Errorf("replicasets = %v", rs)
	}
	code, list := getJSON(t, s, "/apis/batch/v1/jobs")
	if code != 200 || list["apiVersion"] != "batch/v1" || list["kind"] != "JobList" {
		t.Errorf("jobs list = %d %v %v", code, list["apiVersion"], list["kind"])
	}
	events := listAll(t, s, "/api/v1/events")
	warnings := 0
	for _, e := range events {
		if e.(Object)["type"] == "Warning" {
			warnings++
		}
	}
	if warnings == 0 {
		t.Error("no warning events")
	}
	if n := len(listAll(t, s, "/apis/networking.k8s.io/v1/ingresses")); n != 0 {
		t.Errorf("ingresses = %d, want an empty list", n)
	}
	if code, _ := getJSON(t, s, "/apis/networking.k8s.io/v1/nope"); code != 404 {
		t.Errorf("unknown kind = %d, want 404", code)
	}
	if code, _ := getJSON(t, s, "/apis/batch/v1/deployments"); code != 404 {
		t.Errorf("deployments under batch/v1 = %d, want 404", code)
	}
	// Secrets carry data, as in a real cluster, so the no-secret-values rule is exercised.
	secrets := listAll(t, s, "/api/v1/namespaces/ns-01/secrets")
	if len(secrets) == 0 || secrets[0].(Object)["data"] == nil {
		t.Errorf("secrets = %v", secrets)
	}

	code, pm := getJSON(t, s, "/apis/metrics.k8s.io/v1beta1/namespaces/ns-00/pods")
	if code != 200 || pm["kind"] != "PodMetricsList" || len(pm["items"].([]any)) == 0 {
		t.Fatalf("pod metrics = %d %v", code, pm["kind"])
	}
	first := pm["items"].([]any)[0].(Object)
	if first["metadata"].(Object)["namespace"] != "ns-00" || len(first["containers"].([]any)) != 2 {
		t.Errorf("pod metrics item = %v", first)
	}
	code, nm := getJSON(t, s, "/apis/metrics.k8s.io/v1beta1/nodes")
	if code != 200 || nm["kind"] != "NodeMetricsList" || len(nm["items"].([]any)) != 8 {
		t.Errorf("node metrics = %d %v %d", code, nm["kind"], len(nm["items"].([]any)))
	}
}

func TestSeededKindsAreWatchable(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 10, 1)
	SeedCluster(s, time.Now())
	res, err := http.Get(s.BaseURL() + "/api/v1/nodes?watch=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	if !lines.Scan() || !strings.Contains(lines.Text(), "BOOKMARK") {
		t.Fatalf("first watch line = %q", lines.Text())
	}
	s.Put("MODIFIED", Object{"apiVersion": "v1", "kind": "Node", "metadata": Object{"name": "node-03"}, "spec": Object{"unschedulable": true}})
	if !lines.Scan() || !strings.Contains(lines.Text(), `"MODIFIED"`) || !strings.Contains(lines.Text(), "node-03") {
		t.Fatalf("watch line = %q", lines.Text())
	}
}

func TestHistoryLimitAnswersGoneForOldResourceVersions(t *testing.T) {
	s := New()
	defer s.Close()
	s.SetHistoryLimit(5)
	var rvs []string
	for i := 0; i < 12; i++ {
		o := s.Put("ADDED", Object{"kind": "ConfigMap", "metadata": Object{"name": "c" + string(rune('a'+i)), "namespace": "default"}})
		rvs = append(rvs, o["metadata"].(Object)["resourceVersion"].(string))
	}
	s.mu.Lock()
	kept := len(s.history)
	s.mu.Unlock()
	if kept != 5 {
		t.Fatalf("history kept %d events, want 5", kept)
	}
	read := func(rv string) string {
		res, err := http.Get(s.BaseURL() + "/api/v1/configmaps?watch=1&resourceVersion=" + rv)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		sc.Scan()
		return sc.Text()
	}
	if line := read(rvs[2]); !strings.Contains(line, `"code":410`) {
		t.Errorf("watch from a dropped version = %q, want a 410 ERROR", line)
	}
	// From the newest dropped version every later event is still there: replay, no 410.
	if line := read(rvs[6]); !strings.Contains(line, `"ADDED"`) || !strings.Contains(line, `"ch"`) {
		t.Errorf("watch from the floor = %q, want the replay of ch", line)
	}
}

func TestSeedClusterAnswersSelfReviews(t *testing.T) {
	s := New()
	defer s.Close()
	SeedCluster(s, time.Now())
	s.Forbid("secrets", true)
	review := func(resource string) Object {
		body := `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","spec":{"resourceAttributes":{"verb":"list","resource":"` + resource + `"}}}`
		res, err := http.Post(s.BaseURL()+ssarPath, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out Object
		_ = json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode != 201 {
			t.Fatalf("review %s = %d", resource, res.StatusCode)
		}
		return out["status"].(Object)
	}
	if st := review("pods"); st["allowed"] != true {
		t.Errorf("pods review = %v", st)
	}
	if st := review("secrets"); st["allowed"] != false {
		t.Errorf("forbidden secrets review = %v", st)
	}
	res, err := http.Post(s.BaseURL()+selfReviewPath, "application/json", strings.NewReader(`{"kind":"SelfSubjectReview"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Errorf("self review = %d", res.StatusCode)
	}
	// A plain server does not answer them.
	plain := New()
	defer plain.Close()
	res, err = http.Post(plain.BaseURL()+ssarPath, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Errorf("plain server review = %d, want 404", res.StatusCode)
	}
}

// A pod's pod-template-hash ends its ReplicaSet's name, as in a real cluster, so the UI's owner
// resolution (and the Problems fold that relies on it) sees the fake cluster's pods as a Deployment's.
func TestGeneratedPodsCarryTheirReplicaSetsHash(t *testing.T) {
	for i := 0; i < 10; i++ {
		pod := Pod("ns-00", "app-1-"+ReplicaSetHash+"-00001", i)
		meta := pod["metadata"].(Object)
		hash := meta["labels"].(Object)["pod-template-hash"].(string)
		owner := meta["ownerReferences"].([]any)[0].(Object)["name"].(string)
		if !strings.HasSuffix(owner, "-"+hash) {
			t.Fatalf("pod %d: ReplicaSet %s, pod-template-hash %s", i, owner, hash)
		}
	}
}

// Rubban asks for the metadata alone where it needs names and labels; a list that came with everything
// would hide a reader that takes more.
func TestAMetadataOnlyListCarriesNothingElse(t *testing.T) {
	s := New()
	defer s.Close()
	s.Put("ADDED", Object{"kind": "ConfigMap", "metadata": Object{"name": "a", "namespace": "default", "labels": Object{"app": "x"}}, "data": Object{"k": "v"}})
	req, _ := http.NewRequest("GET", s.BaseURL()+"/api/v1/configmaps", nil)
	req.Header.Set("Accept", "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var list Object
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	item := list["items"].([]any)[0].(Object)
	if list["kind"] != "PartialObjectMetadataList" || item["data"] != nil || item["metadata"].(Object)["labels"].(Object)["app"] != "x" {
		t.Fatalf("%v", list)
	}
	if _, whole := getJSON(t, s, "/api/v1/configmaps"); whole["items"].([]any)[0].(Object)["data"] == nil {
		t.Fatalf("any other client gets the objects: %v", whole)
	}
}
