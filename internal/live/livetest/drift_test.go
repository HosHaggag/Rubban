package livetest

import (
	"testing"
	"time"
)

func TestStagingDriftDiffersWhereItSays(t *testing.T) {
	prod, staging := New(), New()
	defer prod.Close()
	defer staging.Close()
	for _, s := range []*Server{prod, staging} {
		SeedPods(s, 300, 2)
		SeedCluster(s, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	}
	ApplyStagingDrift(staging)
	image := func(s *Server, name string) string {
		_, d := getJSON(t, s, "/apis/apps/v1/namespaces/ns-00/deployments/"+name)
		return d["spec"].(Object)["template"].(Object)["spec"].(Object)["containers"].([]any)[0].(Object)["image"].(string)
	}
	if a, b := image(prod, "app-5"), image(staging, "app-5"); a == b || b[len(b)-6:] != ":1.5.0" {
		t.Errorf("app-5 images %s / %s", a, b)
	}
	if a, b := image(prod, "app-1"), image(staging, "app-1"); a != b {
		t.Errorf("app-1 should not drift: %s / %s", a, b)
	}
	replicas := func(s *Server) int {
		_, d := getJSON(t, s, "/apis/apps/v1/namespaces/ns-00/deployments/app-3")
		return intOf(d["spec"].(Object)["replicas"])
	}
	if replicas(staging) != replicas(prod)-1 {
		t.Errorf("app-3 replicas %d / %d", replicas(prod), replicas(staging))
	}
	if code, _ := getJSON(t, staging, "/apis/apps/v1/namespaces/ns-00/deployments/app-36"); code != 404 {
		t.Errorf("app-36 on staging = %d, want missing", code)
	}
	if code, _ := getJSON(t, prod, "/apis/apps/v1/namespaces/ns-00/deployments/app-36"); code != 200 {
		t.Errorf("app-36 on prod = %d", code)
	}
	_, cm := getJSON(t, staging, "/api/v1/namespaces/ns-00/configmaps/app-1-config")
	if cm["data"].(Object)["LOG_LEVEL"] != "debug" || cm["data"].(Object)["FEATURE_CHECKOUT_V2"] != "on" {
		t.Errorf("app-1-config = %v", cm["data"])
	}
	if n := len(listAll(t, staging, "/api/v1/namespaces/ns-00/pods?labelSelector=app%3Dapp-36")); n != 0 {
		t.Errorf("app-36 pods left on staging: %d", n)
	}
}
