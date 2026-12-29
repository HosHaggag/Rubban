package livetest

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func request(t *testing.T, s *Server, method, path, contentType, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, s.BaseURL()+path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func TestThePodProxyReachesWhatServePodPutBehindThePort(t *testing.T) {
	s := New()
	defer s.Close()
	s.ServePod("files", "volume-0", 9327, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "%s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
	}))
	const base = "/api/v1/namespaces/files/pods/volume-0"
	for path, want := range map[string]string{base + ":9327/proxy/metrics?x=1": "200 GET /metrics?x=1", base + ":9327/proxy": "200 GET /?", base + ":9327/proxy/": "200 GET /?"} {
		if code, body := request(t, s, "GET", path, "", ""); fmt.Sprint(code, " ", body) != want {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	for _, path := range []string{base + ":80/proxy/metrics", base + "/proxy/metrics", "/api/v1/namespaces/files/pods/other:9327/proxy/metrics"} {
		if code, body := request(t, s, "GET", path, "", ""); code != 404 {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	for _, forbidden := range []string{"pods", "pods/proxy"} {
		s.Forbid(forbidden, true)
		if code, body := request(t, s, "GET", base+":9327/proxy/metrics", "", ""); code != 403 || !strings.Contains(body, `resource \"pods/proxy\"`) {
			t.Errorf("%s forbidden: %d %s", forbidden, code, body)
		}
		s.Forbid(forbidden, false)
	}
}

func TestTheStatusOfARegisteredKindIsWrittenByItself(t *testing.T) {
	s := New()
	defer s.Close()
	s.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	s.Register("clusterissuers", "ClusterIssuer", "cert-manager.io", "v1", "Cluster", nil)
	first := s.Put("ADDED", Object{"kind": "Certificate", "metadata": Object{"name": "web", "namespace": "shop"}, "spec": Object{"secretName": "web-tls"}, "status": Object{"revision": 1}})
	s.Put("ADDED", Object{"kind": "ClusterIssuer", "metadata": Object{"name": "ca"}})
	const web = "/apis/cert-manager.io/v1/namespaces/shop/certificates/web"
	version := func(o Object) string { return o["metadata"].(Object)["resourceVersion"].(string) }
	put := func(resourceVersion string) (int, string) {
		return request(t, s, "PUT", web+"/status", "application/json", `{"metadata":{"name":"web","resourceVersion":"`+resourceVersion+`"},"spec":{"secretName":"other"},"status":{"revision":2}}`)
	}
	if code, body := put(version(first)); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	_, now := getJSON(t, s, web)
	if now["spec"].(Object)["secretName"] != "web-tls" || fmt.Sprint(now["status"]) != "map[revision:2]" {
		t.Fatalf("only the status changes: %v", now)
	}
	if code, body := put(version(first)); code != 409 || !strings.Contains(body, "the object has been modified") {
		t.Fatalf("a stale resourceVersion: %d %s", code, body)
	}
	if code, body := request(t, s, "PATCH", web+"/status", "application/merge-patch+json", `{"status":{"note":"x"}}`); code != 200 || !strings.Contains(body, `"note":"x"`) || !strings.Contains(body, `"revision":2`) {
		t.Fatalf("patch: %d %s", code, body)
	}
	if code, body := request(t, s, "GET", web+"/status", "", ""); code != 200 || !strings.Contains(body, `"kind":"Certificate"`) {
		t.Fatalf("get: %d %s", code, body)
	}
	if code, body := request(t, s, "PATCH", "/apis/cert-manager.io/v1/clusterissuers/ca/status", "application/merge-patch+json", `{"status":{"ready":true}}`); code != 200 {
		t.Fatalf("cluster scoped: %d %s", code, body)
	}
	if code, _ := request(t, s, "GET", "/apis/cert-manager.io/v1/namespaces/shop/certificates/missing/status", "", ""); code != 404 {
		t.Fatalf("missing: %d", code)
	}
	if code, _ := request(t, s, "GET", "/apis/apps/v1/namespaces/shop/deployments/web/status", "", ""); code != 404 {
		t.Fatalf("a built-in kind has none here: %d", code)
	}
	s.Forbid("certificates/status", true)
	if code, _ := put(""); code != 403 {
		t.Fatalf("forbidden: %d", code)
	}
}
