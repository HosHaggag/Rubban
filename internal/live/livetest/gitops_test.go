package livetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func gitopsServer(t *testing.T, staging bool) *Server {
	t.Helper()
	s := New()
	t.Cleanup(s.Close)
	s.SetPageSize(500)
	SeedPods(s, 20, 4)
	SeedCluster(s, time.Now())
	SeedGitOps(s, time.Now(), staging)
	return s
}

func TestHelmReleaseSecretsDecodeAsHelmStoresThem(t *testing.T) {
	s := gitopsServer(t, false)
	code, list := do(t, s, "GET", "/api/v1/namespaces/platform/secrets?labelSelector=owner%3Dhelm", "", "")
	if code != 200 {
		t.Fatalf("list = %d", code)
	}
	items := list["items"].([]any)
	if len(items) != 6 { // ingress-nginx 3 revisions, cert-manager 1, payments-api 2
		t.Fatalf("%d release secrets, want 6", len(items))
	}
	_, secret := do(t, s, "GET", "/api/v1/namespaces/platform/secrets/sh.helm.release.v1.payments-api.v2", "", "")
	if secret["type"] != "helm.sh/release.v1" || secret["metadata"].(Object)["labels"].(Object)["status"] != "failed" {
		t.Fatalf("payments-api v2 = %v", secret["metadata"])
	}
	release, err := DecodeHelmRelease(secret["data"].(Object)["release"].(string))
	if err != nil {
		t.Fatal(err)
	}
	info := release["info"].(map[string]any)
	chart := release["chart"].(map[string]any)["metadata"].(map[string]any)
	if release["name"] != "payments-api" || release["version"] != float64(2) || info["status"] != "failed" || chart["version"] != "2.4.0" {
		t.Fatalf("decoded release = %v %v %v", release["name"], info, chart)
	}
	if !strings.Contains(release["manifest"].(string), "name: payments-api-config") {
		t.Fatalf("manifest = %q", release["manifest"])
	}
	if code, _ := do(t, s, "GET", "/api/v1/namespaces/platform/configmaps/payments-api-config", "", ""); code != 200 {
		t.Fatalf("the ConfigMap the release manages = %d", code)
	}
}

func TestStagingGitOpsDrift(t *testing.T) {
	s := gitopsServer(t, true)
	if code, _ := do(t, s, "GET", "/api/v1/namespaces/platform/secrets/sh.helm.release.v1.cert-manager.v1", "", ""); code != 404 {
		t.Fatalf("cert-manager on staging = %d, want 404", code)
	}
	_, v4 := do(t, s, "GET", "/api/v1/namespaces/platform/secrets/sh.helm.release.v1.ingress-nginx.v4", "", "")
	release, err := DecodeHelmRelease(v4["data"].(Object)["release"].(string))
	if err != nil || release["chart"].(map[string]any)["metadata"].(map[string]any)["version"] != "4.12.0" {
		t.Fatalf("ingress-nginx v4 on staging = %v %v", err, release["chart"])
	}
	_, v3 := do(t, s, "GET", "/api/v1/namespaces/platform/secrets/sh.helm.release.v1.ingress-nginx.v3", "", "")
	if v3["metadata"].(Object)["labels"].(Object)["status"] != "superseded" {
		t.Fatalf("ingress-nginx v3 on staging is not superseded")
	}
	_, app := do(t, s, "GET", "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/storefront", "", "")
	if app["spec"].(Object)["source"].(Object)["targetRevision"] != "v1.9.0-rc.1" {
		t.Fatalf("storefront on staging = %v", app["spec"])
	}
	if code, _ := do(t, s, "GET", "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/preview-env", "", ""); code != 200 {
		t.Fatalf("preview-env on staging = %d", code)
	}
}

func TestArgoCDIsDiscoverableWithApplications(t *testing.T) {
	s := gitopsServer(t, false)
	_, crd := do(t, s, "GET", "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/applications.argoproj.io", "", "")
	if crd["spec"].(Object)["group"] != "argoproj.io" {
		t.Fatalf("CRD = %v", crd)
	}
	res, err := http.Get(s.BaseURL() + "/apis")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), `"argoproj.io"`) || !strings.Contains(string(body), `"applications"`) {
		t.Fatalf("discovery has no argoproj.io applications")
	}
	_, list := do(t, s, "GET", "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications", "", "")
	if n := len(list["items"].([]any)); n != len(ArgoApps) {
		t.Fatalf("%d applications, want %d", n, len(ArgoApps))
	}
	_, billing := do(t, s, "GET", "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/billing", "", "")
	status := billing["status"].(Object)
	if status["operationState"].(Object)["phase"] != "Error" || len(status["history"].([]any)) != 2 || status["health"].(Object)["status"] != "Missing" {
		t.Fatalf("billing status = %v", status)
	}
}

func TestArgoOperationIsCompletedLikeTheController(t *testing.T) {
	old := ArgoOperationDelay
	ArgoOperationDelay = 10 * time.Millisecond
	defer func() { ArgoOperationDelay = old }()
	s := gitopsServer(t, false)
	const path = "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/storefront"
	if code, _ := do(t, s, "PATCH", path, "application/merge-patch+json", `{"operation":{"initiatedBy":{"username":"rubban"},"sync":{"revision":"abc123"}}}`); code != 200 {
		t.Fatalf("patch = %d", code)
	}
	var app Object
	for i := 0; i < 100; i++ {
		_, app = do(t, s, "GET", path, "", "")
		if app["operation"] == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	status := app["status"].(Object)
	history := status["history"].([]any)
	last := history[len(history)-1].(Object)
	if app["operation"] != nil || status["operationState"].(Object)["phase"] != "Succeeded" || status["sync"].(Object)["status"] != "Synced" || last["revision"] != "abc123" || last["id"] != float64(4) {
		t.Fatalf("after the operation: operation=%v status=%v", app["operation"], status)
	}
	// A dry run finishes without changing the sync state or the history.
	do(t, s, "PATCH", path, "application/merge-patch+json", `{"status":{"sync":{"status":"OutOfSync"}},"operation":{"sync":{"dryRun":true}}}`)
	time.Sleep(100 * time.Millisecond)
	_, app = do(t, s, "GET", path, "", "")
	status = app["status"].(Object)
	if app["operation"] != nil || status["sync"].(Object)["status"] != "OutOfSync" || len(status["history"].([]any)) != 4 {
		t.Fatalf("after a dry run: operation=%v sync=%v history=%d", app["operation"], status["sync"], len(status["history"].([]any)))
	}
}

func TestChartRepositoryServesIndexAndArchives(t *testing.T) {
	s := gitopsServer(t, false)
	get := func(path string) (int, []byte) {
		res, err := http.Get(s.BaseURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}
	before := len(s.Requests())
	code, index := get(ChartsPath + "index.yaml")
	if code != 200 || !strings.Contains(string(index), "  ingress-nginx:\n") || !strings.Contains(string(index), s.BaseURL()+ChartsPath+"ingress-nginx-4.12.0.tgz") {
		t.Fatalf("index = %d %s", code, index)
	}
	code, archive := get(ChartsPath + "ingress-nginx-4.12.0.tgz")
	if code != 200 {
		t.Fatalf("archive = %d", code)
	}
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		body, _ := io.ReadAll(tr)
		names[h.Name] = string(body)
	}
	if !strings.Contains(names["ingress-nginx/Chart.yaml"], "version: 4.12.0") || !strings.Contains(names["ingress-nginx/templates/configmap.yaml"], "{{ .Release.Name }}-config") {
		t.Fatalf("archive files = %v", names)
	}
	if code, _ := get(ChartsPath + "nope-1.0.0.tgz"); code != 404 {
		t.Fatalf("unknown chart = %d", code)
	}
	if after := len(s.Requests()); after != before {
		t.Fatalf("chart downloads were recorded as cluster requests (%d -> %d)", before, after)
	}
	plain := New()
	defer plain.Close()
	if res, err := http.Get(plain.BaseURL() + ChartsPath + "index.yaml"); err != nil || res.StatusCode != 404 {
		t.Fatalf("a server without SeedGitOps serves charts: %v %v", err, res.StatusCode)
	}
}

// protobufSecret encodes a Secret the way client-go's typed client sends it.
func protobufSecret(name, namespace string, labels map[string]string, data map[string][]byte, typ string) []byte {
	field := func(num int, b []byte) []byte {
		out := []byte{byte(num<<3 | 2)}
		l := len(b)
		for l >= 0x80 {
			out = append(out, byte(l)|0x80)
			l >>= 7
		}
		return append(append(out, byte(l)), b...)
	}
	entry := func(k string, v []byte) []byte { return append(field(1, []byte(k)), field(2, v)...) }
	meta := append(field(1, []byte(name)), field(3, []byte(namespace))...)
	meta = append(meta, 0x38, 0x05) // generation = 5 (a varint field, skipped)
	for k, v := range labels {
		meta = append(meta, field(11, entry(k, []byte(v)))...)
	}
	secret := field(1, meta)
	for k, v := range data {
		secret = append(secret, field(2, entry(k, v))...)
	}
	secret = append(secret, field(3, []byte(typ))...)
	unknown := append(field(1, append(field(1, []byte("v1")), field(2, []byte("Secret"))...)), field(2, secret)...)
	return append([]byte("k8s\x00"), unknown...)
}

func TestProtobufSecretsAreStored(t *testing.T) {
	s := New()
	defer s.Close()
	body := protobufSecret("sh.helm.release.v1.demo.v1", "platform", map[string]string{"owner": "helm", "status": "deployed"}, map[string][]byte{"release": []byte("H4sI-not-really")}, "helm.sh/release.v1")
	req, _ := http.NewRequest("POST", s.BaseURL()+"/api/v1/namespaces/platform/secrets", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/vnd.kubernetes.protobuf")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("protobuf create = %d", res.StatusCode)
	}
	_, got := do(t, s, "GET", "/api/v1/namespaces/platform/secrets/sh.helm.release.v1.demo.v1", "", "")
	if got["type"] != "helm.sh/release.v1" || got["metadata"].(Object)["labels"].(Object)["owner"] != "helm" || got["data"].(Object)["release"] != "SDRzSS1ub3QtcmVhbGx5" {
		t.Fatalf("stored = %v", got)
	}
	// Other kinds in protobuf are refused with 415, like an unknown format; a DELETE's protobuf
	// DeleteOptions body is not read.
	req, _ = http.NewRequest("POST", s.BaseURL()+"/api/v1/namespaces/platform/configmaps", bytes.NewReader([]byte("k8s\x00\x0a\x0b\x0a\x02v1\x12\x05Other")))
	req.Header.Set("Content-Type", "application/vnd.kubernetes.protobuf")
	if res, err = http.DefaultClient.Do(req); err != nil || res.StatusCode != 415 {
		t.Fatalf("protobuf of another kind = %v %d", err, res.StatusCode)
	}
	req, _ = http.NewRequest("DELETE", s.BaseURL()+"/api/v1/namespaces/platform/secrets/sh.helm.release.v1.demo.v1", bytes.NewReader([]byte("k8s\x00\x0a\x00")))
	req.Header.Set("Content-Type", "application/vnd.kubernetes.protobuf")
	if res, err = http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatalf("protobuf delete = %v %d", err, res.StatusCode)
	}
}
