package addons

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

func TestMetricsAreReadFromThePrometheusText(t *testing.T) {
	m := parseMetrics(`# HELP store_volumes Volumes.
# TYPE store_volumes gauge
store_volumes{collection="",type="volume"} 6
store_volumes{collection="a,b=\"c\"\\d\n",type="volume"} 6 1735430000000
store_volumes { type = "shard" } 3
store_volumes{type="ec",} 4
store_max 395
store_bytes{name="/data1",type="all"} 2.0957446144e+10
store_broken{type="x} 1
store_no_value{type="x"}
store_text{type="x"} many
store_odd NaN
store_limit +Inf
other_volumes{type="volume"} 100
`, "store_")
	if got := m.count("store_volumes", "type", "volume"); got != 12 {
		t.Errorf("sum of a label: %d", got)
	}
	if got := m.count("store_volumes"); got != 16 { // the pair written with spaces is not the format: passed over
		t.Errorf("sum of all: %d", got)
	}
	if m.count("store_max") != 395 || m.count("store_bytes", "type", "all") != 20957446144 {
		t.Errorf("%v", m)
	}
	if got := m["store_volumes"][1].labels["collection"]; got != "a,b=\"c\"\\d\n" {
		t.Errorf("escapes: %q", got)
	}
	for _, name := range []string{"store_broken", "store_no_value", "store_text", "other_volumes"} {
		if m[name] != nil {
			t.Errorf("%s: %v", name, m[name])
		}
	}
	if m.count("store_odd") != 0 || m.count("store_limit") != 0 || !math.IsNaN(m["store_odd"][0].value) {
		t.Errorf("what is no number adds nothing: %v %v", m["store_odd"], m["store_limit"])
	}
	if m.known("store_absent") != nil || *m.known("store_max") != 395 {
		t.Error("a metric that is not there is not a zero")
	}
}

func page(text string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(text))
	})
}

func masterPage(leader, frozen, lacking int) http.Handler {
	return page(fmt.Sprintf(`SeaweedFS_build_info{commit="60e76eee9",sizelimit="30GB",version="4.59"} 1
SeaweedFS_master_is_leader %d
SeaweedFS_master_volume_growth_frozen %d
SeaweedFS_master_under_replicated_volumes{collection="",rp="010"} %d
SeaweedFS_master_under_replicated_volumes{collection="_meta",rp="010"} 1
SeaweedFS_master_volume_layout_writable{collection="",rp="010"} 6
SeaweedFS_master_volume_layout_writable{collection="_meta",rp="010"} 6
SeaweedFS_master_volume_layout_crowded{collection="",rp="010"} 2
`, leader, frozen, lacking))
}

const volumePage = `SeaweedFS_build_info{commit="60e76eee9",sizelimit="30GB",version="4.59"} 1
SeaweedFS_master_is_leader 0
SeaweedFS_volumeServer_volumes{collection="",type="volume"} 6
SeaweedFS_volumeServer_volumes{collection="_meta",type="volume"} 6
SeaweedFS_volumeServer_volumes{collection="_meta",type="ec_shards"} 50
SeaweedFS_volumeServer_max_volumes 395
SeaweedFS_volumeServer_read_only_volumes{collection="",type="IsReadOnly"} 1
SeaweedFS_volumeServer_read_only_volumes{collection="",type="isDiskSpaceLow"} 7
SeaweedFS_volumeServer_resource{name="/data1",type="all"} 2.0957446144e+10
SeaweedFS_volumeServer_resource{name="/data1",type="free"} 2.0938416128e+10
SeaweedFS_volumeServer_resource{name="/data1",type="used"} 1.9030016e+07
SeaweedFS_volumeServer_disk_error_status{name="/data1",type="error"} 1
SeaweedFS_volumeServer_io_quarantine{kind="volume"} 2
SeaweedFS_volumeServer_io_quarantine{kind="ec_shard"} 0
`

// files is a SeaweedFS as its chart installs it, with the masters and volume servers given.
func files(api *livetest.Server, release string, masters, volumes int) labels {
	l := helm("seaweedfs", release, "seaweedfs-4.59.0")
	workload := func(kind, name, part string, desired, ready int) {
		add(api, kind, "files", release+"-"+name, component(l, part), kobj.Obj{"spec": kobj.Obj{"replicas": desired}, "status": kobj.Obj{"readyReplicas": ready}})
	}
	workload("Deployment", "worker", "worker", 1, 1)
	workload("Deployment", "s3", "s3", 2, 1)
	workload("StatefulSet", "admin", "admin", 1, 1)
	workload("StatefulSet", "filer", "filer", 1, 1)
	workload("StatefulSet", "volume", "volume", volumes, volumes)
	workload("StatefulSet", "master", "master", masters, masters)
	for part, n := range map[string]int{"master": masters, "volume": volumes} {
		for i := range n {
			addPod(api, "files", fmt.Sprintf("%s-%s-%d", release, part, i), component(l, part), "StatefulSet/"+release+"-"+part, true,
				kobj.Obj{"name": "seaweedfs", "ports": []any{kobj.Obj{"containerPort": 9333}, kobj.Obj{"containerPort": 9327, "name": "metrics"}}})
		}
	}
	service := func(name, part string, ports ...string) {
		headless, name, _ := strings.Cut(name, " ")
		if name == "" {
			headless, name = "", headless
		} else {
			headless += " "
		}
		addService(api, svc("files", headless+release+"-"+name, component(l, part), component(l, part), ports...))
	}
	service("headless master", "master", "swfs-master:9333", "swfs-master-grpc:19333", "metrics:9327")
	service("headless volume", "volume", "swfs-volume:8080", "metrics:9327")
	service("headless filer", "filer", "swfs-filer:8888", "swfs-s3:8333")
	service("headless filer-client", "filer", "swfs-filer:8888", "swfs-s3:8333")
	service("s3", "s3", "swfs-s3:8333", "swfs-s3-tls:8443")
	service("admin", "admin", "http:12535")
	return l
}

func seaweed(t *testing.T, f *servertest.Fixture, query string) []map[string]any {
	t.Helper()
	r := f.Get("/api/addons/seaweedfs?context=dev" + query)
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	var out []map[string]any
	for _, item := range r.Value["instances"].([]any) {
		out = append(out, item.(map[string]any))
	}
	return out
}

func asJSON(v any) string { data, _ := json.Marshal(v); return string(data) }

func TestTheSeaweedPageShowsComponentsAddressesAndHealth(t *testing.T) {
	api := cluster(t)
	files(api, "store", 2, 2)
	api.ServePod("files", "store-master-0", 9327, masterPage(0, 0, 40)) // a follower's numbers are old
	api.ServePod("files", "store-master-1", 9327, masterPage(1, 0, 2))
	api.ServePod("files", "store-volume-0", 9327, page(volumePage))
	api.ServePod("files", "store-volume-1", 9327, page(strings.ReplaceAll(volumePage, "type=\"IsReadOnly\"} 1", "type=\"IsReadOnly\"} 0")))
	f := servertest.NewLive(t, api, nil)
	got := seaweed(t, f, "")
	if len(got) != 1 {
		t.Fatalf("%d instances", len(got))
	}
	server := func(pod string, readOnly int) kobj.Obj {
		return kobj.Obj{"pod": pod, "volumes": 12, "maxVolumes": 395, "readOnly": readOnly, "diskBytes": 20957446144, "diskUsedBytes": 19030016, "diskErrors": 1, "quarantined": 2}
	}
	row := func(component, kind, name string, ready, desired int) kobj.Obj {
		return kobj.Obj{"component": component, "kind": kind, "name": name, "ready": ready, "desired": desired}
	}
	want := kobj.Obj{"namespace": "files", "name": "store", "version": "4.59",
		"components": []any{row("master", "StatefulSet", "store-master", 2, 2), row("volume", "StatefulSet", "store-volume", 2, 2), row("filer", "StatefulSet", "store-filer", 1, 1),
			row("s3", "Deployment", "store-s3", 1, 2), row("admin", "StatefulSet", "store-admin", 1, 1), row("worker", "Deployment", "store-worker", 1, 1)},
		"endpoints": []any{kobj.Obj{"what": "S3", "address": "http://store-s3.files:8333"}, kobj.Obj{"what": "S3 with TLS", "address": "https://store-s3.files:8443"},
			kobj.Obj{"what": "Filer", "address": "http://store-filer-client.files:8888"}, kobj.Obj{"what": "Master", "address": "store-master.files:9333"}},
		"health": kobj.Obj{"leader": "store-master-1", "growthFrozen": false, "underReplicated": 3, "writable": 12, "crowded": 2,
			"volumeServers": []any{server("store-volume-0", 1), server("store-volume-1", 0)}, "notes": []any{}},
		"notes": []any{}}
	if asJSON(got[0]) != asJSON(want) {
		t.Fatalf("\n got %s\nwant %s", asJSON(got[0]), asJSON(want))
	}
	if other := seaweed(t, f, "&namespace=other"); len(other) != 0 {
		t.Fatalf("%v", other)
	}
	if r := f.Get("/api/addons/seaweedfs?context=dev&namespace=other"); string(r.Raw) != `{"instances":[]}` {
		t.Fatalf("%s", r.Raw)
	}
}

// The operator (a Seaweed of seaweed.seaweedfs.com) labels everything as the chart does and names the
// ports otherwise; the admin login is in the Secret the Seaweed names.
func TestAnInstallationMadeByTheOperator(t *testing.T) {
	api := cluster(t)
	part := func(component string) labels {
		return labels{"app.kubernetes.io/name": "seaweedfs", "app.kubernetes.io/instance": "store", "app.kubernetes.io/managed-by": "seaweedfs-operator", "app.kubernetes.io/component": component}
	}
	for _, name := range []string{"master", "volume", "filer", "admin"} {
		add(api, "StatefulSet", "files", "store-"+name, part(name), kobj.Obj{"spec": kobj.Obj{"replicas": 1}, "status": kobj.Obj{"readyReplicas": 1}})
	}
	for name, ports := range map[string][]string{"master": {"master-http:9333", "master-grpc:19333"}, "filer": {"filer-http:8888", "filer-grpc:18888", "filer-s3:8333"}, "admin": {"admin-http:23646", "admin-grpc:33646"}} {
		addService(api, svc("files", "store-"+name, part(name), part(name), ports...))
		addService(api, svc("files", "headless store-"+name+"-peer", part(name), part(name), ports...))
	}
	addService(api, svc("files", "store-s3", part("s3"), part("s3"), "s3-https:8443"))
	addService(api, svc("other", "search-master", labels{"app.kubernetes.io/component": "master"}, nil, "master-http:9333")) // another product's
	addPod(api, "files", "store-master-0", part("master"), "StatefulSet/store-master", true, kobj.Obj{"name": "master", "ports": []any{kobj.Obj{"containerPort": 9333, "name": "master-http"}, kobj.Obj{"containerPort": 5555, "name": "master-metrics"}}})
	api.ServePod("files", "store-master-0", 5555, masterPage(1, 0, 0))
	pod := addPod(api, "files", "store-admin-0", part("admin"), "StatefulSet/store-admin", true, kobj.Obj{"name": "admin", "ports": []any{kobj.Obj{"containerPort": 23646, "name": "admin-http"}}})
	pod["spec"].(livetest.Object)["volumes"] = []any{livetest.Object{"name": "admin-credentials", "secret": livetest.Object{"secretName": "chosen-login"}}}
	addSecret(api, "files", "chosen-login", labels{"adminUser": "root", "adminPassword": "hunter2"})
	f := servertest.NewLive(t, api, nil)

	got := seaweed(t, f, "")
	if len(got) != 1 || len(got[0]["components"].([]any)) != 4 || kobj.ObjOf(got[0]["health"])["leader"] != "store-master-0" {
		t.Fatalf("%s", asJSON(got))
	}
	if addresses := asJSON(got[0]["endpoints"]); addresses != `[{"address":"http://store-filer.files:8333","what":"S3"},{"address":"https://store-s3.files:8443","what":"S3 with TLS"},{"address":"http://store-filer.files:8888","what":"Filer"},{"address":"store-master.files:9333","what":"Master"}]` {
		t.Errorf("%s", addresses)
	}
	for console, want := range map[string]string{"master": "files/store-master:9333", "admin": "files/store-admin:23646"} {
		items := f.Get("/api/addons/consoles?context=dev&addon=seaweedfs&console=" + console).Value["items"].([]any)
		if len(items) != 1 {
			t.Errorf("%s: %s", console, asJSON(items))
			continue
		}
		if one := items[0].(map[string]any); fmt.Sprintf("%v:%v", one["id"], one["port"]) != want {
			t.Errorf("%s: %s", console, asJSON(one))
		}
	}
	login := f.Post("/api/addons/console/credentials", map[string]any{"context": "dev", "addon": "seaweedfs", "console": "admin", "namespace": "files", "service": "store-admin"})
	if login.Status != 200 || login.Value["username"] != "root" || login.Value["password"] != "hunter2" || asJSON(login.Value["source"]) != `{"password":"Secret chosen-login › adminPassword","username":"Secret chosen-login › adminUser"}` {
		t.Errorf("%d %s", login.Status, login.Raw)
	}
}

func TestWhatThePodsDoNotSayIsNotAZero(t *testing.T) {
	old := seaweedPodTimeout
	seaweedPodTimeout = 100 * time.Millisecond
	defer func() { seaweedPodTimeout = old }()
	api := cluster(t)
	files(api, "store", 3, 1)
	api.ServePod("files", "store-master-0", 9327, masterPage(0, 1, 0))
	api.ServePod("files", "store-master-1", 9327, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	f := servertest.NewLive(t, api, nil)
	health := kobj.ObjOf(seaweed(t, f, "")[0]["health"])
	if health["leader"] != nil || health["underReplicated"] != nil || health["writable"] != nil || health["growthFrozen"] != true {
		t.Fatalf("the leader may be the master that was not read: %s", asJSON(health))
	}
	if notes := asJSON(health["notes"]); notes != `["store-master-1 could not be read: no answer in 0 s","store-master-2 could not be read: nothing answers on port 9327 of pod \"store-master-2\"","store-volume-0 could not be read: nothing answers on port 9327 of pod \"store-volume-0\""]` {
		t.Fatalf("%s", notes)
	}
	// Every master was read and none leads: that is known.
	api.ServePod("files", "store-master-1", 9327, masterPage(0, 0, 0))
	api.ServePod("files", "store-master-2", 9327, page("SeaweedFS_master_is_leader 0\n"))
	if health = kobj.ObjOf(seaweed(t, f, "")[0]["health"]); health["leader"] != "" || health["underReplicated"] != nil {
		t.Fatalf("%s", asJSON(health))
	}
	// A leader that does not report a number: an older version.
	api.ServePod("files", "store-master-2", 9327, page("SeaweedFS_master_is_leader 1\nSeaweedFS_master_volume_layout_writable 3\n"))
	if health = kobj.ObjOf(seaweed(t, f, "")[0]["health"]); health["leader"] != "store-master-2" || health["underReplicated"] != nil || health["writable"] != 3.0 {
		t.Fatalf("%s", asJSON(health))
	}
}

func TestWithoutPodsProxyThePageSaysWhatItNeeds(t *testing.T) {
	api := cluster(t)
	files(api, "store", 1, 1)
	api.ServePod("files", "store-master-0", 9327, masterPage(1, 0, 0))
	api.Forbid("pods/proxy", true)
	f := servertest.NewLive(t, api, nil)
	got := seaweed(t, f, "")[0]
	if got["health"] != nil || got["version"] != "4.59.0" || len(got["components"].([]any)) != 6 {
		t.Fatalf("%s", asJSON(got))
	}
	if notes := got["notes"].([]any); len(notes) != 1 || notes[0] != "The numbers come from the pods' metrics pages, which this sign-in may not read: it needs get on pods/proxy in namespace files." {
		t.Fatalf("%s", asJSON(got["notes"]))
	}
	// Without the pods at all the rest is still there.
	api.Forbid("pods", true)
	got = seaweed(t, f, "")[0]
	if notes := asJSON(got["notes"]); got["health"] != nil || len(got["components"].([]any)) != 6 || !strings.Contains(notes, "Pods could not be listed") || !strings.Contains(notes, "No master or volume server pod was found") {
		t.Fatalf("%s", asJSON(got))
	}
	for _, kind := range []string{"statefulsets", "deployments", "daemonsets", "services"} {
		api.Forbid(kind, true)
	}
	if r := f.Get("/api/addons/seaweedfs?context=dev"); r.Status != 403 {
		t.Fatalf("nothing may be read: %d %s", r.Status, r.Raw)
	}
}

func TestManyVolumeServersAreNotAllRead(t *testing.T) {
	api := cluster(t)
	files(api, "store", 1, seaweedVolumePods+3)
	api.ServePod("files", "store-master-0", 9327, masterPage(1, 0, 0))
	for i := range seaweedVolumePods + 3 {
		api.ServePod("files", fmt.Sprintf("store-volume-%d", i), 9327, page(volumePage))
	}
	f := servertest.NewLive(t, api, nil)
	health := kobj.ObjOf(seaweed(t, f, "")[0]["health"])
	if n := len(health["volumeServers"].([]any)); n != seaweedVolumePods || asJSON(health["notes"]) != `["Only the first 20 of 23 volume servers were read."]` {
		t.Fatalf("%d %s", n, asJSON(health["notes"]))
	}
	if n := api.Count(func(r string) bool { return strings.HasPrefix(r, livetest.PodsPath) }); n != seaweedVolumePods+1 {
		t.Fatalf("%d pages read", n)
	}
}

func TestOnePodThatIsEverythingIsReadOnce(t *testing.T) {
	api := cluster(t)
	l := component(helm("seaweedfs", "one", "seaweedfs-4.59.0"), "seaweedfs-all-in-one")
	add(api, "Deployment", "files", "one-seaweedfs-all-in-one", l, kobj.Obj{"spec": kobj.Obj{}, "status": kobj.Obj{"readyReplicas": 1}})
	addPod(api, "files", "one-0", l, "Deployment/one", true, kobj.Obj{"name": "seaweedfs"})
	api.ServePod("files", "one-0", 9327, page(strings.ReplaceAll(volumePage, "is_leader 0", "is_leader 1")))
	f := servertest.NewLive(t, api, nil)
	health := kobj.ObjOf(seaweed(t, f, "")[0]["health"])
	if health["leader"] != "one-0" || len(health["volumeServers"].([]any)) != 1 || api.Count(func(r string) bool { return strings.HasPrefix(r, livetest.PodsPath) }) != 1 {
		t.Fatalf("%s", asJSON(health))
	}
}

func TestASeaweedUnderAnotherNameIsFoundByItsPorts(t *testing.T) {
	api := cluster(t)
	l := helm("store", "prod", "seaweedfs-4.59.0")
	add(api, "StatefulSet", "files", "prod-store-master", component(l, "master"), kobj.Obj{"spec": kobj.Obj{"replicas": 1}, "status": kobj.Obj{}})
	addService(api, svc("files", "headless prod-store-master", component(l, "master"), nil, "swfs-master:9333"))
	addService(api, svc("files", "web", labels{"app.kubernetes.io/name": "web"}, nil, "http:80"))
	f := servertest.NewLive(t, api, nil)
	got := seaweed(t, f, "")
	if len(got) != 1 || got[0]["name"] != "prod" || !reflect.DeepEqual(got[0]["endpoints"], []any{map[string]any{"what": "Master", "address": "prod-store-master.files:9333"}}) {
		t.Fatalf("%s", asJSON(got))
	}
}
