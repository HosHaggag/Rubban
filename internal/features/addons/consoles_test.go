package addons

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// addPod stores a running pod and returns it; owner is the workload it belongs to, as "Kind/name".
func addPod(api *livetest.Server, namespace, name string, l labels, owner string, ready bool, containers ...kobj.Obj) livetest.Object {
	kind, ownerName, _ := strings.Cut(owner, "/")
	labelled := livetest.Object{}
	for k, v := range l {
		labelled[k] = v
	}
	status := "False"
	if ready {
		status = "True"
	}
	list := []any{}
	for _, c := range containers {
		list = append(list, c)
	}
	return api.Put("ADDED", livetest.Object{"kind": "Pod",
		"metadata": livetest.Object{"name": name, "namespace": namespace, "labels": labelled, "ownerReferences": []any{livetest.Object{"kind": kind, "name": ownerName, "controller": true}}},
		"spec":     livetest.Object{"containers": list},
		"status":   livetest.Object{"phase": "Running", "conditions": []any{livetest.Object{"type": "Ready", "status": status}}}})
}

func addSecret(api *livetest.Server, namespace, name string, values labels) {
	data := livetest.Object{}
	for k, v := range values {
		data[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	api.Put("ADDED", livetest.Object{"kind": "Secret", "metadata": livetest.Object{"name": name, "namespace": namespace}, "data": data})
}

func fromSecret(name, secret, key string) kobj.Obj {
	return kobj.Obj{"name": name, "valueFrom": kobj.Obj{"secretKeyRef": kobj.Obj{"name": secret, "key": key}}}
}

// store is the admin dashboard of a SeaweedFS as its chart installs it.
func store(api *livetest.Server, env ...any) {
	l := component(helm("seaweedfs", "store", "seaweedfs-4.59.0"), "admin")
	addService(api, svc("files", "store-seaweedfs-admin", l, l, "http:12535", "grpc:22535", "legacy-http:23646"))
	addPod(api, "files", "store-seaweedfs-admin-0", l, "StatefulSet/store-seaweedfs-admin", true,
		kobj.Obj{"name": "log", "image": "busybox:1.36"},
		kobj.Obj{"name": "seaweedfs", "image": "chrislusf/seaweedfs:4.59", "env": env, "ports": []any{kobj.Obj{"containerPort": 12535, "name": "http"}}})
}

var admin = map[string]any{"context": "dev", "addon": "seaweedfs", "console": "admin", "namespace": "files", "service": "store-seaweedfs-admin"}

func with(body map[string]any, changes ...any) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for i := 0; i+1 < len(changes); i += 2 {
		out[changes[i].(string)] = changes[i+1]
	}
	return out
}

func TestTheConsoleListSaysWhereTheLoginIsAndNeverWhatItIs(t *testing.T) {
	api := cluster(t)
	store(api, kobj.Obj{"name": "WEED_ADMIN_USER", "value": "root-of-files"}, fromSecret("WEED_ADMIN_PASSWORD", "store-login", "password"))
	addSecret(api, "files", "store-login", labels{"password": "hunter2"})
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/addons/consoles?context=dev&addon=seaweedfs&console=admin")
	want := map[string]any{"id": "files/store-seaweedfs-admin", "namespace": "files", "service": "store-seaweedfs-admin", "port": 12535.0, "portName": "http", "scheme": "http", "headless": false,
		"kind": "StatefulSet", "pods": map[string]any{"ready": 1.0, "total": 1.0}, "pod": "store-seaweedfs-admin-0", "image": "chrislusf/seaweedfs:4.59", "version": "4.59", "path": "/", "note": "",
		"login": map[string]any{"username": "WEED_ADMIN_USER on the container", "password": "Secret store-login › password"}}
	if r.Status != 200 || !reflect.DeepEqual(r.Value["items"], []any{want}) {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	for _, value := range []string{"root-of-files", "hunter2", base64.StdEncoding.EncodeToString([]byte("hunter2"))} {
		if strings.Contains(string(r.Raw), value) {
			t.Fatalf("the list carries a credential: %s", r.Raw)
		}
	}
	if api.Count(func(r string) bool { return strings.Contains(r, "/secrets") }) != 0 {
		t.Fatal("the list read a Secret")
	}
	// The catalog's labels go into the request, so a cluster with thousands of Services answers with one.
	if api.Count(func(r string) bool {
		return strings.HasPrefix(r, "/api/v1/services?") && strings.Contains(r, "labelSelector=app.kubernetes.io%2Fcomponent%3Dadmin%2Capp.kubernetes.io%2Fname%3Dseaweedfs")
	}) != 1 {
		t.Fatalf("requests %v", api.Requests())
	}
	if r := f.Get("/api/addons/consoles?context=dev&addon=seaweedfs&console=admin&namespace=other"); r.Status != 200 || string(r.Raw) != `{"items":[]}` {
		t.Fatalf("another namespace: %d %s", r.Status, r.Raw)
	}
	for query, status := range map[string]int{"addon=seaweedfs&console=admin": 400, "context=dev&addon=nothing&console=admin": 404, "context=dev&addon=seaweedfs&console=nothing": 404, "context=dev&addon=seaweedfs&console=admin&namespace=No": 400} {
		if r := f.Get("/api/addons/consoles?" + query); r.Status != status {
			t.Errorf("%s: %d %s", query, r.Status, r.Raw)
		}
	}
}

func TestOneConsoleForTheTwoServicesOfAPrometheus(t *testing.T) {
	api := cluster(t)
	pod := labels{"app.kubernetes.io/name": "prometheus", "operator.prometheus.io/name": "stack"}
	addService(api, svc("monitoring", "headless prometheus-operated", nil, labels{"app.kubernetes.io/name": "prometheus"}, "http-web:9090:http-web"))
	addService(api, svc("monitoring", "stack-prometheus", nil, pod, "http-web:9090:9090"))
	addPod(api, "monitoring", "prometheus-stack-0", pod, "StatefulSet/prometheus-stack", true, kobj.Obj{"name": "prometheus", "image": "quay.io/prometheus/prometheus:v3.5.0", "ports": []any{kobj.Obj{"name": "http-web", "containerPort": 9090}}})
	// Another namespace has only the operator's own Service.
	addService(api, svc("shop", "headless prometheus-operated", nil, labels{"app.kubernetes.io/name": "prometheus"}, "web:9090:web"))
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/addons/consoles?context=dev&addon=prometheus-operator&console=prometheus")
	var got []string
	for _, item := range r.Value["items"].([]any) {
		m := item.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v %v", m["id"], m["headless"], m["kind"], m["login"]))
	}
	if !reflect.DeepEqual(got, []string{"monitoring/stack-prometheus false StatefulSet <nil>", "shop/prometheus-operated true Service <nil>"}) {
		t.Fatalf("%q", got)
	}
	scan := f.Get("/api/addons?context=dev")
	if n := scan.Value["found"].(map[string]any)["prometheus-operator"].(map[string]any)["consoles"].(map[string]any)["prometheus"]; n != 2.0 {
		t.Fatalf("the scan counts %v, the list has 2", n)
	}
	if r := f.Post("/api/addons/console/credentials", map[string]any{"context": "dev", "addon": "prometheus-operator", "console": "prometheus", "namespace": "monitoring", "service": "stack-prometheus"}); r.Status != 404 || r.Value["error"] != "This console has no saved login." {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
}

// With routePrefix: /prometheus every path of a Prometheus moves; the pod's health check says where to.
func TestAPrometheusUnderAPathOfItsOwn(t *testing.T) {
	api := cluster(t)
	l := labels{"app.kubernetes.io/name": "prometheus"}
	addService(api, svc("monitoring", "stack-prometheus", nil, l, "http-web:9090:9090"))
	addPod(api, "monitoring", "prometheus-stack-0", l, "StatefulSet/prometheus-stack", true, kobj.Obj{"name": "prometheus", "image": "prometheus:v3.5.0", "ports": []any{kobj.Obj{"name": "http-web", "containerPort": 9090}},
		"readinessProbe": kobj.Obj{"httpGet": kobj.Obj{"port": "http-web", "scheme": "HTTP", "path": "/prometheus/-/ready"}}})
	f := servertest.NewLive(t, api, nil)
	item := f.Get("/api/addons/consoles?context=dev&addon=prometheus-operator&console=prometheus").Value["items"].([]any)[0].(map[string]any)
	if item["path"] != "/prometheus/" || item["scheme"] != "http" {
		t.Fatalf("%v", item)
	}
	c := addonByID("prometheus-operator").console("prometheus")
	paths := c.pathsUnder("/prometheus")
	for _, want := range []string{"/prometheus$", "/prometheus/$", "/prometheus/query$", "/prometheus/assets/", "/prometheus/api/v1/series$"} {
		if !slices.Contains(paths, want) {
			t.Errorf("%s is not in %v", want, paths)
		}
	}
	if len(paths) != len(c.Paths)+1 || !reflect.DeepEqual(c.pathsUnder(""), c.Paths) || addonByID("grafana").Consoles[0].pathsUnder("/x") != nil {
		t.Errorf("%v", paths)
	}

	for path, want := range map[string]string{
		"/prometheus/-/ready": "/prometheus", "/team-a/prometheus.v3/-/healthy": "/team-a/prometheus.v3", "/-/ready": "", "/api/health": "", "": "",
		"prometheus/-/ready": "", "//elsewhere.example/-/ready": "", "/../x/-/ready": "", "/a b/-/ready": "", "/a?b=/-/ready": "", "/a$/-/ready": "",
	} {
		if got := servedUnder(kobj.Obj{"livenessProbe": kobj.Obj{"httpGet": kobj.Obj{"path": path}}}); got != want {
			t.Errorf("a health check on %q: %q, want %q", path, got, want)
		}
	}
}

// The Grafana Operator puts no label of Grafana's own on what it makes, only managed-by.
func TestAGrafanaOfTheOperatorBesideOneOfTheChart(t *testing.T) {
	api := cluster(t)
	chart := labels{"app.kubernetes.io/name": "grafana", "app.kubernetes.io/instance": "stack"}
	addService(api, svc("monitoring", "stack-grafana", chart, chart, "http-web:80:3000"))
	operator := labels{"app.kubernetes.io/managed-by": "grafana-operator"}
	addService(api, svc("shop", "boards-service", operator, labels{"app": "boards"}, "grafana:3000"))
	addService(api, svc("shop", "headless boards-alerting", operator, labels{"app": "boards"}, "grafana-alert:9094"))
	both := labels{"app.kubernetes.io/managed-by": "grafana-operator", "app.kubernetes.io/name": "grafana"} // labels of the Grafana object are passed on
	addService(api, svc("team", "labelled-service", both, labels{"app": "labelled"}, "grafana:3000"))
	addPod(api, "shop", "boards-deployment-0", labels{"app": "boards"}, "ReplicaSet/boards-deployment-1", true, kobj.Obj{"name": "grafana", "ports": []any{kobj.Obj{"name": "grafana-http", "containerPort": 3000}},
		"env": []any{fromSecret("GF_SECURITY_ADMIN_USER", "boards-admin-credentials", "GF_SECURITY_ADMIN_USER"), fromSecret("GF_SECURITY_ADMIN_PASSWORD", "boards-admin-credentials", "GF_SECURITY_ADMIN_PASSWORD")}})
	f := servertest.NewLive(t, api, nil)
	var got []string
	for _, item := range f.Get("/api/addons/consoles?context=dev&addon=grafana&console=grafana").Value["items"].([]any) {
		one := item.(map[string]any)
		got = append(got, fmt.Sprintf("%v:%v %v", one["id"], one["port"], kobj.ObjOf(one["login"])["password"]))
	}
	want := []string{"monitoring/stack-grafana:80 Secret stack-grafana › admin-password", "shop/boards-service:3000 Secret boards-admin-credentials › GF_SECURITY_ADMIN_PASSWORD",
		"team/labelled-service:3000 Secret labelled-service › admin-password"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if api.Count(func(r string) bool {
		return strings.HasPrefix(r, "/api/v1/services?") && !strings.Contains(r, "labelSelector=")
	}) != 0 {
		t.Errorf("all Services were asked for: %v", api.Requests())
	}
	if found := kobj.ObjOf(kobj.ObjOf(f.Get("/api/addons?context=dev").Value["found"])["grafana"]); asJSON(found["namespaces"]) != `["monitoring","shop","team"]` || asJSON(found["consoles"]) != `{"grafana":3}` {
		t.Errorf("%s", asJSON(found))
	}
}

func TestCredentialsComeFromTheEnvironmentElseFromTheSecretOfTheProduct(t *testing.T) {
	login := func(r servertest.Response) string {
		source, _ := r.Value["source"].(map[string]any)
		return fmt.Sprintf("%d %v/%v from %v, %v", r.Status, r.Value["username"], r.Value["password"], source["username"], source["password"])
	}
	for name, c := range map[string]struct {
		env     []any
		secrets map[string]labels
		want    string
	}{
		"both from a Secret": {[]any{fromSecret("WEED_ADMIN_USER", "admin-login", "username"), fromSecret("WEED_ADMIN_PASSWORD", "admin-login", "password")},
			map[string]labels{"admin-login": {"username": "ops", "password": "p+/w"}}, "200 ops/p+/w from Secret admin-login › username, Secret admin-login › password"},
		"literals": {[]any{kobj.Obj{"name": "WEED_ADMIN_USER", "value": "ops"}, kobj.Obj{"name": "WEED_ADMIN_PASSWORD", "value": "open"}}, nil,
			"200 ops/open from WEED_ADMIN_USER on the container, WEED_ADMIN_PASSWORD on the container"},
		"a password alone goes with the default user": {[]any{fromSecret("WEED_ADMIN_PASSWORD", "admin-login", "password")}, map[string]labels{"admin-login": {"password": "x"}},
			"200 admin/x from the default user, Secret admin-login › password"},
		"nothing in the environment: the chart's Secret": {nil, map[string]labels{"store-seaweedfs-admin-secret": {"adminUser": "root", "adminPassword": "y"}},
			"200 root/y from Secret store-seaweedfs-admin-secret › adminUser, Secret store-seaweedfs-admin-secret › adminPassword"},
		"the next Secret when the first has not the keys": {nil, map[string]labels{"store-seaweedfs-admin-secret": {"other": "z"}, "store-admin-secret": {"adminUser": "root", "adminPassword": "z"}},
			"200 root/z from Secret store-admin-secret › adminUser, Secret store-admin-secret › adminPassword"},
		"nowhere": {nil, nil, "404 <nil>/<nil> from <nil>, <nil>"},
	} {
		api := cluster(t)
		store(api, c.env...)
		for secret, values := range c.secrets {
			addSecret(api, "files", secret, values)
		}
		f := servertest.NewLive(t, api, nil)
		r := f.Post("/api/addons/console/credentials", admin)
		if got := login(r); got != c.want {
			t.Errorf("%s: %s\n%s", name, got, r.Raw)
		}
		if r.Status == 404 && r.Value["error"] != "This console has no saved login." {
			t.Errorf("%s: %s", name, r.Raw)
		}
	}
}

func TestASecretThatMayNotBeReadIsNamed(t *testing.T) {
	api := cluster(t)
	store(api, fromSecret("WEED_ADMIN_USER", "admin-login", "username"), fromSecret("WEED_ADMIN_PASSWORD", "admin-login", "password"))
	api.Forbid("secrets", true)
	f := servertest.NewLive(t, api, nil)
	r := f.Post("/api/addons/console/credentials", admin)
	if r.Status != 403 || r.Value["error"] != "Secret admin-login in files may not be read with this sign-in: it needs get on secrets in that namespace." {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
}

// The routes that open tunnels and read logins take nothing the catalog does not describe.
func TestAServiceThatIsNotTheConsoleIsRefused(t *testing.T) {
	api := cluster(t)
	store(api)
	addService(api, svc("files", "database", labels{"app": "db"}, labels{"app": "db"}, "http:5432"))
	addSecret(api, "files", "database-secret", labels{"adminUser": "u", "adminPassword": "p"})
	f := servertest.NewLive(t, api, nil)
	for _, route := range []string{"/api/addons/console/credentials", "/api/addons/console/open"} {
		for _, c := range []struct {
			body   map[string]any
			status int
		}{
			{with(admin, "service", "database"), 404}, {with(admin, "service", "missing"), 404}, {with(admin, "namespace", "other"), 404},
			{with(admin, "addon", "x"), 404}, {with(admin, "console", "x"), 404},
			{with(admin, "namespace", ""), 400}, {with(admin, "namespace", "*"), 400}, {with(admin, "service", "-x"), 400}, {with(admin, "context", ""), 400},
		} {
			if r := f.Post(route, c.body); r.Status != c.status {
				t.Errorf("%s %v: %d %s", route, c.body, r.Status, r.Raw)
			}
		}
	}
	if r := f.Post("/api/addons/console/credentials", with(admin, "service", "database")); r.Value["error"] != "Service database in files is not Admin dashboard." {
		t.Errorf("%s", r.Raw)
	}
	if r := f.Post("/api/addons/console/open", map[string]any{"context": "dev", "addon": "istio", "console": "kiali", "namespace": "files", "service": "kiali"}); r.Status != 400 || !strings.Contains(string(r.Raw), "opens in the browser") {
		t.Errorf("%d %s", r.Status, r.Raw)
	}
	if n := api.Count(func(r string) bool { return strings.Contains(r, "/secrets") || strings.Contains(r, "portforward") }); n != 0 {
		t.Errorf("%d Secrets or tunnels for refused requests", n)
	}
}

// tunnel is a kubectl port-forward that is ready at once.
type tunnel struct {
	hooks server.ChildHooks
	once  sync.Once
}

func (c *tunnel) Kill() { c.once.Do(func() { go c.hooks.Exited(-1) }) }

func TestOpeningAConsoleStartsItsTunnel(t *testing.T) {
	api := cluster(t)
	store(api)
	f := servertest.NewLive(t, api, nil)
	var mu sync.Mutex
	var spawned [][]string
	forwards.UseSpawner(f.B, func(_ string, args, _ []string, hooks server.ChildHooks) (server.ChildProc, error) {
		mu.Lock()
		spawned = append(spawned, args)
		mu.Unlock()
		child := &tunnel{hooks: hooks}
		time.AfterFunc(5*time.Millisecond, func() { hooks.Output("Forwarding from 127.0.0.1:40123 -> 12535\n") })
		return child, nil
	})
	r := f.Post("/api/addons/console/open", admin)
	if r.Status != 200 || r.Value["localPort"] != 40123.0 || r.Value["path"] != "/" || r.Value["url"] == "" || r.Value["origin"] == "" || r.Value["forwardId"] == "" {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if len(spawned) != 1 || strings.Join(spawned[0], " ") != "--context=dev --namespace=files port-forward services/store-seaweedfs-admin :12535 --address=127.0.0.1" {
		t.Fatalf("%v", spawned)
	}
	// Opened again it is the same console.
	if again := f.Post("/api/addons/console/open", admin); again.Value["url"] != r.Value["url"] || len(spawned) != 1 {
		t.Fatalf("%s then %s", r.Raw, again.Raw)
	}
}

// Argo's server speaks https on a port called web; only its own health check says so.
func TestThePodsHealthCheckSaysWhatThePortSpeaks(t *testing.T) {
	api := cluster(t)
	container := func(scheme string) kobj.Obj {
		return kobj.Obj{"name": "argo-server", "image": "quay.io/argoproj/argocli:v3.7.1", "ports": []any{kobj.Obj{"name": "web", "containerPort": 2746}},
			"readinessProbe": kobj.Obj{"httpGet": kobj.Obj{"port": 2746, "scheme": scheme, "path": "/"}}}
	}
	for ns, scheme := range map[string]string{"argo": "HTTPS", "plain": "HTTP"} {
		addService(api, svc(ns, "argo-server", nil, labels{"app": "argo-server"}, "web:2746:2746"))
		addPod(api, ns, "argo-server-1", labels{"app": "argo-server"}, "ReplicaSet/argo-server-5d", true, container(scheme))
	}
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/addons/consoles?context=dev&addon=argo-workflows&console=server")
	var got []string
	for _, item := range r.Value["items"].([]any) {
		m := item.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v %v", m["namespace"], m["scheme"], m["kind"], m["version"]))
	}
	if !reflect.DeepEqual(got, []string{"argo https Deployment v3.7.1", "plain http Deployment v3.7.1"}) {
		t.Fatalf("%q", got)
	}
}
