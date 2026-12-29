package addons

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// The cluster `fakeapi -addons -gitops` serves, as the browser tests see it.
func fakeCluster(t *testing.T) (*servertest.Fixture, *livetest.Server) {
	t.Helper()
	api := livetest.New()
	api.SetPageSize(500)
	now := time.Now()
	livetest.SeedPods(api, 60, 4)
	livetest.SeedCluster(api, now)
	livetest.SeedGitOps(api, now, false)
	livetest.SeedPrometheus(api, now, 0)
	livetest.SeedAddons(api, now)
	return servertest.NewLive(t, api, func(servertest.Call) server.Result { return servertest.Out("", 0) }), api
}

func TestTheFakeClusterRunsTheAddonsItNames(t *testing.T) {
	f, _ := fakeCluster(t)
	r := f.Get("/api/addons?context=dev")
	if r.Status != 200 || r.Value["partial"] != false {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if got, want := foundIDs(r), append([]string{"argocd"}, livetest.SeededAddons...); !reflect.DeepEqual(got, want) {
		t.Fatalf("found %v, the fake says %v", got, want)
	}
	consoles := map[string]string{}
	for id, item := range r.Value["found"].(map[string]any) {
		f := item.(map[string]any)
		consoles[id] = fmt.Sprint(f["namespaces"], f["version"], f["consoles"])
	}
	// The RabbitMQ in billing has nothing but its container to be known by, and containers are looked at
	// only where nothing else says that the product runs: its console page lists it all the same.
	for id, want := range map[string]string{
		"argocd": "[]map[]", "rabbitmq": "[mq]map[]", "seaweedfs": "[seaweedfs]4.59.0map[admin:1 master:1]", "cert-manager": "[cert-manager]v1.18.2map[]",
		"prometheus-operator": "[monitoring]0.85.0map[alertmanager:1 prometheus:1]", "grafana": "[monitoring]9.4.4map[grafana:1]", "loki": "[monitoring]6.40.0map[]", "alloy": "[monitoring]1.2.1map[ui:1]",
	} {
		if consoles[id] != want {
			t.Errorf("%s: %s, want %s", id, consoles[id], want)
		}
	}
	// Every console the scan counts is in the list, and the seeded logins come out of it only on request.
	for id, item := range r.Value["found"].(map[string]any) {
		for console, n := range item.(map[string]any)["consoles"].(map[string]any) {
			list := f.Get("/api/addons/consoles?context=dev&addon=" + id + "&console=" + console)
			if items, _ := list.Value["items"].([]any); float64(len(items)) != n {
				t.Errorf("%s/%s: %d in the list, the scan counts %v", id, console, len(items), n)
			}
			for _, password := range []string{livetest.SeaweedLogin.Password, livetest.GrafanaLogin.Password} {
				if strings.Contains(string(list.Raw), password) || strings.Contains(string(r.Raw), password) {
					t.Errorf("%s/%s: a password in the answer", id, console)
				}
			}
		}
	}
	for _, c := range []struct {
		addon, console, namespace, service string
		login                              livetest.Login
	}{
		{"seaweedfs", "admin", livetest.SeaweedNamespace, "seaweedfs-admin", livetest.SeaweedLogin},
		{"grafana", "grafana", livetest.MonitoringNamespace, "grafana", livetest.GrafanaLogin},
	} {
		r := f.Post("/api/addons/console/credentials", map[string]any{"context": "dev", "addon": c.addon, "console": c.console, "namespace": c.namespace, "service": c.service})
		if r.Status != 200 || r.Value["username"] != c.login.User || r.Value["password"] != c.login.Password || !strings.HasPrefix(r.Value["source"].(map[string]any)["password"].(string), "Secret "+c.login.Secret+" › ") {
			t.Errorf("%s: %d %s", c.addon, r.Status, r.Raw)
		}
	}
}

func TestTheFakeSeaweedHasAProblemOfEachKindToShow(t *testing.T) {
	f, api := fakeCluster(t)
	in := seaweed(t, f, "")
	if len(in) != 1 || in[0]["version"] != "4.59" || len(in[0]["components"].([]any)) != 6 || len(in[0]["endpoints"].([]any)) != 3 {
		t.Fatalf("%s", asJSON(in))
	}
	health := in[0]["health"].(map[string]any)
	servers := health["volumeServers"].([]any)
	if health["leader"] != "seaweedfs-master-0" || health["underReplicated"] != 1.0 || health["writable"] != 11.0 || len(servers) != 2 || servers[1].(map[string]any)["diskUsedBytes"] != 18652045000.0 || len(health["notes"].([]any)) != 0 {
		t.Fatalf("%s", asJSON(health))
	}
	api.Forbid("pods/proxy", true)
	if in = seaweed(t, f, ""); in[0]["health"] != nil || len(in[0]["notes"].([]any)) != 1 {
		t.Fatalf("%s", asJSON(in))
	}
}
