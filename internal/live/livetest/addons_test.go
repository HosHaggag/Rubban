package livetest

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSeedAddonsIsAWholeCluster(t *testing.T) {
	s := New()
	defer s.Close()
	s.SetPageSize(500)
	SeedPods(s, 40, 2)
	SeedCluster(s, time.Now())
	SeedPrometheus(s, time.Now(), 0)
	SeedAddons(s, time.Now())

	// Every Service that selects something selects a pod, and every pod has an owner that exists.
	names := map[string]bool{}
	pods := listAll(t, s, "/api/v1/pods")
	for _, kind := range []string{"statefulsets", "deployments", "daemonsets", "replicasets"} {
		for _, o := range listAll(t, s, "/apis/apps/v1/"+kind) {
			meta := o.(Object)["metadata"].(Object)
			names[fmt.Sprint(meta["namespace"], "/", meta["uid"])] = true
		}
	}
	seeded := map[string]bool{SeaweedNamespace: true, CertManagerNamespace: true, MonitoringNamespace: true, "mq": true, "billing": true}
	for _, p := range pods {
		meta := p.(Object)["metadata"].(Object)
		owners, _ := meta["ownerReferences"].([]any)
		if ns, _ := meta["namespace"].(string); seeded[ns] && (len(owners) != 1 || !names[fmt.Sprint(ns, "/", owners[0].(Object)["uid"])]) {
			t.Errorf("%v/%v has no owner in the cluster: %v", ns, meta["name"], owners)
		}
	}
	for _, o := range listAll(t, s, "/api/v1/services") {
		service := o.(Object)
		meta := service["metadata"].(Object)
		selector, _ := service["spec"].(Object)["selector"].(Object)
		found := false
		for _, p := range pods {
			pod := p.(Object)["metadata"].(Object)
			labels, _ := pod["labels"].(Object)
			all := pod["namespace"] == meta["namespace"]
			for k, v := range selector {
				all = all && labels[k] == v
			}
			found = found || all
		}
		if ns, _ := meta["namespace"].(string); seeded[ns] && !found {
			t.Errorf("no pod behind Service %v/%v", ns, meta["name"])
		}
	}
	// The kinds are served, defined and listed in discovery, one of them in a second version of its group.
	discovered := discoveredResources(t, s)
	for _, crd := range listAll(t, s, "/apis/apiextensions.k8s.io/v1/customresourcedefinitions") {
		spec := crd.(Object)["spec"].(Object)
		version := spec["versions"].([]any)[0].(Object)["name"].(string)
		plural := spec["names"].(Object)["plural"].(string)
		if !discovered[spec["group"].(string)+"/"+plural] {
			t.Errorf("%s is not in discovery", plural)
		}
		if items := listAll(t, s, "/apis/"+spec["group"].(string)+"/"+version+"/"+plural); len(items) == 0 && plural != "issuers" {
			t.Errorf("no %s", plural)
		}
	}
	_, groups := getJSON(t, s, "/apis")
	for _, g := range groups["items"].([]any) {
		if group := g.(Object); group["metadata"].(Object)["name"] == "monitoring.coreos.com" {
			versions := group["versions"].([]any)
			if len(versions) != 2 || versions[0].(Object)["version"] != "v1" || versions[1].(Object)["version"] != "v1alpha1" {
				t.Errorf("versions %v", versions)
			}
		}
	}
	// Certificates in three states: ready, being issued, failed.
	states := []string{}
	for _, c := range listAll(t, s, "/apis/cert-manager.io/v1/certificates") {
		state := c.(Object)["metadata"].(Object)["name"].(string)
		for _, item := range c.(Object)["status"].(Object)["conditions"].([]any) {
			state += fmt.Sprintf(" %v=%v", item.(Object)["type"], item.(Object)["status"])
		}
		states = append(states, state)
	}
	if got := strings.Join(states, ", "); got != "shop-api Ready=True Issuing=True, shop-legacy Ready=False Issuing=False, shop-web Ready=True" {
		t.Errorf("%s", got)
	}
}

func TestTheSeededConsolesAnswer(t *testing.T) {
	s := New()
	defer s.Close()
	SeedCluster(s, time.Now())
	SeedAddons(s, time.Now())
	proxied := func(namespace, pod string, port int, path string) (int, string) {
		return request(t, s, "GET", fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy%s", namespace, pod, port, path), "", "")
	}
	for _, c := range []struct {
		pod, path, want string
		port            int
	}{
		{"seaweedfs-master-0", "/metrics", "SeaweedFS_master_is_leader 1", 9327},
		{"seaweedfs-volume-1", "/metrics", `SeaweedFS_volumeServer_resource{name="/data1",type="used"} 1.8652045e+10`, 9327},
		{"seaweedfs-master-0", "/", "seaweedfs-volume-1", 9333},
		{"seaweedfs-master-0", "/cluster/status", `"IsLeader":true`, 9333},
		{"seaweedfs-admin-0", "/login", `name="csrf_token"`, 12535},
	} {
		if code, body := proxied(SeaweedNamespace, c.pod, c.port, c.path); code != 200 || !strings.Contains(body, c.want) {
			t.Errorf("%s:%d%s: %d %s", c.pod, c.port, c.path, code, body)
		}
	}
	if code, _ := proxied(SeaweedNamespace, "seaweedfs-volume-0", 9327, "/other"); code != 404 {
		t.Errorf("a metrics server has one page: %d", code)
	}
}

// The page draws its form with a script and posts it as JSON; the cookie is all that says who is in.
func TestTheScriptConsoleSignsInWithACookie(t *testing.T) {
	server := httptest.NewServer(ScriptConsole("Boards", "ann", "secret"))
	defer server.Close()
	jar := map[string]string{}
	do := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		for k, v := range jar {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		for _, c := range res.Cookies() {
			jar[c.Name] = c.Value
		}
		raw, _ := io.ReadAll(res.Body)
		location, _ := url.Parse(res.Header.Get("Location"))
		return res.StatusCode, location.Path + string(raw)
	}
	if code, where := do("GET", "/boards/1", ""); code != 302 || !strings.HasPrefix(where, "/login") {
		t.Fatalf("%d %s", code, where)
	}
	if code, body := do("GET", "/login", ""); code != 200 || !strings.Contains(body, `name="user"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do("POST", "/login", `{"user":"ann","password":"wrong"}`); code != 401 || len(jar) != 0 {
		t.Fatalf("%d %v", code, jar)
	}
	if code, _ := do("POST", "/login", `{"user":"ann","password":"secret"}`); code != 200 || len(jar) != 1 {
		t.Fatalf("%d %v", code, jar)
	}
	if code, body := do("GET", "/", ""); code != 200 || !strings.Contains(body, `alt="User avatar"`) {
		t.Fatalf("%d %s", code, body)
	}
}
