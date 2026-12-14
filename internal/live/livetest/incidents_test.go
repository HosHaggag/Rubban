package livetest

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func incidentServer(t *testing.T) *Server {
	t.Helper()
	s := New()
	t.Cleanup(s.Close)
	SeedPods(s, 40, 2)
	SeedCluster(s, time.Now())
	SeedIncidents(s, time.Now())
	return s
}

func TestEveryIncidentIsServed(t *testing.T) {
	s := incidentServer(t)
	prefix := map[string]string{"pods": "/api/v1", "persistentvolumeclaims": "/api/v1", "secrets": "/api/v1", "resourcequotas": "/api/v1",
		"deployments": "/apis/apps/v1", "jobs": "/apis/batch/v1", "cronjobs": "/apis/batch/v1",
		"services": "/api/v1", "ingresses": "/apis/networking.k8s.io/v1", "horizontalpodautoscalers": "/apis/autoscaling/v2"}
	seen := map[string]bool{}
	for _, inc := range Incidents {
		if seen[inc.Name] {
			t.Errorf("incident %s listed twice", inc.Name)
		}
		seen[inc.Name] = true
		path := prefix[inc.Resource] + "/namespaces/" + IncidentsNamespace + "/" + inc.Resource + "/" + inc.Name
		if inc.Resource == "namespaces" || inc.Resource == "nodes" {
			path = "/api/v1/" + inc.Resource + "/" + inc.Name
		}
		if code, _ := getJSON(t, s, path); code != 200 {
			t.Errorf("%s: GET %s = %d", inc.Name, path, code)
		}
		if inc.Note == "" {
			t.Errorf("%s has no note", inc.Name)
		}
	}
}

func TestPodEventsAreSelectedByInvolvedObject(t *testing.T) {
	s := incidentServer(t)
	events := listAll(t, s, "/api/v1/namespaces/incidents/events?fieldSelector=involvedObject.uid%3Duid-pod-incident-liveness-kills")
	if len(events) != 2 {
		t.Fatalf("events of liveness-kills = %d, want 2", len(events))
	}
	for _, e := range events {
		if e.(Object)["involvedObject"].(Object)["name"] != "liveness-kills" {
			t.Fatalf("foreign event %v", e)
		}
	}
	if n := len(listAll(t, s, "/api/v1/pods?fieldSelector=spec.nodeName%3Dnode-01,metadata.namespace%3Dincidents")); n != 1 {
		t.Errorf("incident pods on node-01 = %d, want 1 (db-0)", n)
	}
	if n := len(listAll(t, s, "/api/v1/namespaces/incidents/pods?labelSelector=app%3Dimage-pull")); n != 1 {
		t.Errorf("label app=image-pull = %d", n)
	}
	if n := len(listAll(t, s, "/api/v1/namespaces/incidents/pods?labelSelector=scenario,app!%3Dimage-pull")); n == 0 {
		t.Error("label exists + != matched nothing")
	}
}

func TestIncidentsKeepTheirStateUnderChurn(t *testing.T) {
	s := incidentServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	Churn(ctx, s, "Pod", 400)
	_, pod := getJSON(t, s, "/api/v1/namespaces/incidents/pods/not-ready")
	cs := pod["status"].(Object)["containerStatuses"].([]any)[0].(Object)
	if cs["ready"] != false || cs["restartCount"] != float64(0) {
		t.Fatalf("churn changed an incident: %v", cs)
	}
}

func TestKubeletSummaryReportsClaimUsage(t *testing.T) {
	s := incidentServer(t)
	_, sum := getJSON(t, s, "/api/v1/nodes/node-01/proxy/stats/summary")
	vols := sum["pods"].([]any)[0].(Object)["volume"].([]any)
	found := false
	for _, v := range vols {
		vm := v.(Object)
		if vm["pvcRef"].(Object)["name"] == "data-nearly-full" {
			found = true
			if used, capacity := vm["usedBytes"].(float64), vm["capacityBytes"].(float64); used/capacity < 0.95 {
				t.Errorf("data-nearly-full at %.0f%%", 100*used/capacity)
			}
		}
	}
	if !found {
		t.Fatalf("no data-nearly-full volume in %v", vols)
	}
	_, light := getJSON(t, s, "/api/v1/nodes/node-01/proxy/stats/summary?only_cpu_and_memory=true")
	if _, has := light["pods"].([]any)[0].(Object)["volume"]; has {
		t.Error("only_cpu_and_memory kept the volumes")
	}
	if code, other := getJSON(t, s, "/api/v1/nodes/node-03/proxy/stats/summary"); code != 200 || other["node"] == nil {
		t.Errorf("summary of a node without volumes = %d", code)
	}
	if code, _ := getJSON(t, s, "/api/v1/nodes/nope/proxy/stats/summary"); code != 404 {
		t.Errorf("summary of an unknown node = %d", code)
	}
}

func TestIncidentCertificatesAreRealAndNearExpiry(t *testing.T) {
	s := incidentServer(t)
	for name, check := range map[string]func(time.Duration) bool{
		"tls-expiring": func(left time.Duration) bool { return left > 9*24*time.Hour && left < 11*24*time.Hour },
		"tls-expired":  func(left time.Duration) bool { return left < 0 },
	} {
		_, secret := getJSON(t, s, "/api/v1/namespaces/incidents/secrets/"+name)
		raw, _ := base64.StdEncoding.DecodeString(secret["data"].(Object)["tls.crt"].(string))
		block, _ := pem.Decode(raw)
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !check(time.Until(cert.NotAfter)) || !strings.HasPrefix(cert.Subject.CommonName, name) {
			t.Errorf("%s: not after %v, CN %s", name, cert.NotAfter, cert.Subject.CommonName)
		}
		if key, _ := base64.StdEncoding.DecodeString(secret["data"].(Object)["tls.key"].(string)); !strings.Contains(string(key), "PRIVATE KEY") {
			t.Errorf("%s has no key", name)
		}
	}
}
