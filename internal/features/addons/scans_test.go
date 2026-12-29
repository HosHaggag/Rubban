package addons

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	_ "github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// cluster is a fake API server that serves workloads and Services, and what a test adds.
func cluster(t *testing.T) *livetest.Server {
	t.Helper()
	api := livetest.New()
	api.SetPageSize(500)
	api.Register("services", "Service", "", "v1", "Namespaced", nil)
	api.Register("statefulsets", "StatefulSet", "apps", "v1", "Namespaced", nil)
	api.Register("daemonsets", "DaemonSet", "apps", "v1", "Namespaced", nil)
	return api
}

func add(api *livetest.Server, kind, namespace, name string, l labels, rest kobj.Obj) {
	labelled := livetest.Object{}
	for k, v := range l {
		labelled[k] = v
	}
	object := livetest.Object{"kind": kind, "metadata": livetest.Object{"name": name, "namespace": namespace, "labels": labelled}}
	for k, v := range rest {
		object[k] = v
	}
	api.Put("ADDED", object)
}

func addService(api *livetest.Server, service kobj.Obj) {
	service["kind"] = "Service"
	api.Put("ADDED", service)
}

// scanRequests counts what reached the API server but the watch of nothing: every read of a scan.
func scanRequests(api *livetest.Server) int { return api.Count(func(string) bool { return true }) }

func foundIDs(r servertest.Response) []string {
	var ids []string
	found, _ := r.Value["found"].(map[string]any)
	for _, a := range Catalog { // in catalog order, so that the tests can compare lists
		if found[a.ID] != nil {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func TestAScanSaysWhatTheClusterRuns(t *testing.T) {
	api := cluster(t)
	api.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	sw := helm("seaweedfs", "seaweedfs", "seaweedfs-4.59.0")
	// A manifest kept in an annotation carries whatever the user wrote into it.
	add(api, "StatefulSet", "files", "seaweedfs-master", component(sw, "master"), kobj.Obj{"spec": kobj.Obj{"template": kobj.Obj{"env": "hunter2"}}})
	add(api, "Deployment", "shop", "web", labels{"app": "web"}, nil)
	addService(api, svc("files", "seaweedfs-admin", component(sw, "admin"), component(sw, "admin"), "http:12535"))
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/addons?context=dev")
	want := map[string]any{
		"cert-manager": map[string]any{"evidence": []any{"API group cert-manager.io, 1 kind"}, "namespaces": []any{}, "version": "", "workloads": []any{}, "consoles": map[string]any{}},
		"seaweedfs": map[string]any{"evidence": []any{"StatefulSet seaweedfs-master in files"}, "namespaces": []any{"files"}, "version": "4.59.0",
			"workloads": []any{map[string]any{"kind": "StatefulSet", "namespace": "files", "name": "seaweedfs-master"}}, "consoles": map[string]any{"admin": 1.0}},
	}
	if r.Status != 200 || !reflect.DeepEqual(r.Value["found"], want) {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if r.Value["scope"] != "" || r.Value["partial"] != false || !reflect.DeepEqual(r.Value["notes"], []any{}) {
		t.Fatalf("%s", r.Raw)
	}
	if at, err := time.Parse(time.RFC3339, r.Value["scannedAt"].(string)); err != nil || time.Since(at) > time.Minute {
		t.Fatalf("scannedAt %v %v", at, err)
	}
	if strings.Contains(string(r.Raw), "hunter2") {
		t.Fatalf("a pod template in the answer: %s", r.Raw)
	}
	// Names and labels are all the scan asks for, and it reads no pods and no Secrets.
	for _, request := range api.Requests() {
		if strings.Contains(request, "/pods") || strings.Contains(request, "/secrets") || strings.Contains(request, "configmaps") {
			t.Errorf("the scan read %s", request)
		}
	}
	if len(f.Commands()) != 0 {
		t.Errorf("the scan ran %v", f.Commands())
	}
	for _, bad := range []string{"/api/addons", "/api/addons?context=dev&namespace=No"} {
		if r := f.Get(bad); r.Status != 400 {
			t.Errorf("%s: %d", bad, r.Status)
		}
	}
}

func TestAScanIsKeptForFiveMinutes(t *testing.T) {
	api := cluster(t)
	config := "https://one.example"
	var mu sync.Mutex
	f := servertest.NewLive(t, api, func(c servertest.Call) server.Result {
		mu.Lock()
		defer mu.Unlock()
		if servertest.HasArg(c.Args, "view") {
			return servertest.Out(kobj.Obj{"contexts": []any{kobj.Obj{"name": "dev", "context": kobj.Obj{"cluster": "c"}}}, "clusters": []any{kobj.Obj{"name": "c", "cluster": kobj.Obj{"server": config}}}}, 0)
		}
		return servertest.Out(kobj.Obj{}, 0)
	})
	f.Get("/api/contexts") // the first reading of the kubeconfig
	get := func(query string) (ids []string, requests int) {
		t.Helper()
		before := scanRequests(api)
		r := f.Get("/api/addons?context=dev" + query)
		if r.Status != 200 {
			t.Fatalf("%d %s", r.Status, r.Raw)
		}
		return foundIDs(r), scanRequests(api) - before
	}
	if ids, n := get(""); len(ids) != 0 || n == 0 {
		t.Fatalf("first scan: %v, %d requests", ids, n)
	}
	add(api, "Deployment", "monitoring", "loki", labels{"app.kubernetes.io/name": "loki"}, nil)
	api.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	// A second call within five minutes makes no request, whatever namespace the page looks at.
	for _, query := range []string{"", "&namespace=shop", "&namespace=*"} {
		if ids, n := get(query); len(ids) != 0 || n != 0 {
			t.Fatalf("%q: %v, %d requests", query, ids, n)
		}
	}
	// Look again reads everything again, the kinds too.
	if ids, n := get("&refresh=1"); !reflect.DeepEqual(ids, []string{"loki", "cert-manager"}) || n == 0 {
		t.Fatalf("refresh: %v, %d requests", ids, n)
	}
	st := stateOf(f.B)
	st.mu.Lock()
	st.now = func() time.Time { return time.Now().Add(4 * time.Minute) }
	st.mu.Unlock()
	if _, n := get(""); n != 0 {
		t.Fatalf("after four minutes: %d requests", n)
	}
	st.mu.Lock()
	st.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	st.mu.Unlock()
	if _, n := get(""); n == 0 {
		t.Fatal("after six minutes the answer is too old")
	}
	// The context name now means another cluster.
	if _, n := get(""); n != 0 {
		t.Fatalf("kept again: %d requests", n)
	}
	mu.Lock()
	config = "https://two.example"
	mu.Unlock()
	f.Get("/api/contexts")
	if _, n := get(""); n == 0 {
		t.Fatal("the answer about the old cluster was given for the new one")
	}
}

func TestScansOfOneClusterDoNotRunSideBySide(t *testing.T) {
	api := cluster(t)
	f := servertest.NewLive(t, api, nil)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := f.Get(fmt.Sprintf("/api/addons?context=dev&namespace=ns-%d&refresh=%d", i%3, i%2)); r.Status != 200 {
				t.Errorf("%d %s", r.Status, r.Raw)
			}
		}()
	}
	wg.Wait()
	// Twelve callers, some of them pressing Look again: they share the scans that run instead of starting their own.
	if n := api.Count(func(r string) bool { return strings.HasPrefix(r, "/apis/apps/v1/deployments") }); n < 1 || n > 3 {
		t.Fatalf("%d scans", n)
	}
}

// The user signs in again, or installs something and presses Look again, while a scan is under way.
func TestLookAgainIsNotAnsweredByAScanThatRanBefore(t *testing.T) {
	listing, signedIn := make(chan struct{}), make(chan struct{})
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		select {
		case <-signedIn:
			return servertest.Out(kobj.Obj{"items": []any{}, "groups": []any{}, "resources": []any{}}, 0)
		default:
		}
		if servertest.HasArg(args, "services") {
			close(listing)
		}
		<-signedIn
		return servertest.Fail("error: You must be logged in to the server (Unauthorized)")
	})
	first, again := make(chan servertest.Response, 1), make(chan servertest.Response, 1)
	go func() { first <- f.Get("/api/addons?context=dev") }()
	<-listing
	go func() { again <- f.Get("/api/addons?context=dev&refresh=1") }()
	time.Sleep(50 * time.Millisecond) // for it to find the scan that runs
	close(signedIn)
	if r := <-first; r.Value["code"] != "credentials" {
		t.Errorf("the scan with the old sign-in: %d %s", r.Status, r.Raw)
	}
	if r := <-again; r.Status != 200 {
		t.Errorf("after signing in again: %d %s", r.Status, r.Raw)
	}
}

func TestWorkloadsAreReadPageByPage(t *testing.T) {
	api := cluster(t)
	api.SetPageSize(2)
	for i := range 5 {
		add(api, "Deployment", "a", fmt.Sprintf("web-%d", i), nil, nil)
	}
	add(api, "Deployment", "z", "loki", labels{"app.kubernetes.io/name": "loki"}, nil)
	f := servertest.NewLive(t, api, nil)
	if r := f.Get("/api/addons?context=dev"); !reflect.DeepEqual(foundIDs(r), []string{"loki"}) || r.Value["partial"] != false {
		t.Fatalf("%s", r.Raw)
	}
	pages := api.Count(func(r string) bool { return strings.HasPrefix(r, "/apis/apps/v1/deployments?limit=500") })
	if pages != 3 {
		t.Fatalf("%d pages: %v", pages, api.Requests())
	}
	// A cluster with more pages than the scan reads: what comes after is missing, and it says so.
	api.SetPageSize(1)
	for i := range maxPages {
		add(api, "Deployment", "a", fmt.Sprintf("more-%d", i), nil, nil)
	}
	r := f.Get("/api/addons?context=dev&refresh=1")
	notes := fmt.Sprint(r.Value["notes"])
	if len(foundIDs(r)) != 0 || r.Value["partial"] != true || !strings.Contains(notes, "more than 20000 Deployments") {
		t.Fatalf("%s", r.Raw)
	}
}

// A cluster with more Deployments than its API server lists in the time a reading has.
func TestThePagesThatWereReadInTimeCount(t *testing.T) {
	old := readTimeout
	readTimeout = 1500 * time.Millisecond // enough for one page on a busy machine
	defer func() { readTimeout = old }()
	api := cluster(t)
	api.SetPageSize(1)
	add(api, "Deployment", "monitoring", "a-loki", labels{"app.kubernetes.io/name": "loki"}, nil)
	add(api, "Deployment", "monitoring", "b-tempo", labels{"app.kubernetes.io/name": "tempo"}, nil)
	api.SetPageDelay(time.Minute)
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/addons?context=dev")
	if ids := foundIDs(r); r.Status != 200 || !reflect.DeepEqual(ids, []string{"loki"}) || r.Value["partial"] != true || asJSON(r.Value["notes"]) != `["Deployments did not answer in 1 s, so add-ons known by their Deployments may be missing."]` {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
}

func TestWhatMayNotBeListedIsOneNoteAndTheRestCounts(t *testing.T) {
	api := cluster(t)
	api.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	add(api, "Deployment", "shop", "loki", labels{"app.kubernetes.io/name": "loki"}, nil)
	addService(api, svc("shop", "my-rabbit", nil, labels{"app": "r"}, "management:15672"))
	f := servertest.NewLive(t, api, nil)
	api.Forbid("statefulsets", true)
	r := f.Get("/api/addons?context=dev")
	notes, _ := r.Value["notes"].([]any)
	if r.Status != 200 || r.Value["partial"] != true || r.Value["unread"] != false || r.Value["scope"] != "" || len(notes) != 1 || !reflect.DeepEqual(foundIDs(r), []string{"rabbitmq", "loki", "cert-manager"}) {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if notes[0] != "Rubban may not list StatefulSets with this sign-in, so it looked at the kinds the cluster serves. A product without kinds of its own is not listed: add it from Everything else." {
		t.Fatalf("%q", notes[0])
	}
	// An answer with something missing is asked for again after half a minute, and by another namespace.
	before := scanRequests(api)
	f.Get("/api/addons?context=dev")
	if scanRequests(api) != before {
		t.Fatal("asked again at once")
	}
	st := stateOf(f.B)
	st.mu.Lock()
	st.now = func() time.Time { return time.Now().Add(31 * time.Second) }
	st.mu.Unlock()
	f.Get("/api/addons?context=dev")
	if scanRequests(api) == before {
		t.Fatal("not asked again after half a minute")
	}
}

// refuseAll answers 403 to lists of all namespaces and lets the one namespace through, as for a user
// with a Role in it.
type refuseAll struct {
	Scanner
	namespace string
	mu        sync.Mutex
	asked     []string
}

func (r *refuseAll) ListObjects(_ context.Context, _, resource, namespace string, _ server.ListOptions) (kobj.Obj, error) {
	r.mu.Lock()
	r.asked = append(r.asked, resource+" "+namespace)
	r.mu.Unlock()
	if namespace != r.namespace {
		return nil, apierr.New(resource+" is forbidden", 403)
	}
	return kobj.Obj{"items": []any{svc(namespace, "loki", labels{"app.kubernetes.io/name": "loki"}, nil, "http:3100")}}, nil
}

func (r *refuseAll) RawGet(_ context.Context, _, path string, o server.RawOptions) (any, error) {
	r.mu.Lock()
	r.asked = append(r.asked, path)
	r.mu.Unlock()
	if o.Accept != server.MetadataOnlyAccept {
		return nil, apierr.Bad("workloads are read as metadata only")
	}
	if !strings.HasPrefix(path, "/apis/apps/v1/namespaces/"+r.namespace+"/") {
		return nil, apierr.New("deployments.apps is forbidden", 403)
	}
	return kobj.Obj{"items": []any{kobj.Obj{"metadata": kobj.Obj{"name": "loki", "namespace": r.namespace, "labels": kobj.Obj{"app.kubernetes.io/name": "loki"}}}}}, nil
}

func (r *refuseAll) ServedResources(context.Context, string) (map[string]bool, error) {
	return kindsOf("rollouts.argoproj.io"), nil
}
func (r *refuseAll) ForgetServed(string)                {}
func (r *refuseAll) LiveReady() bool                    { return true }
func (r *refuseAll) TrackRun(context.CancelFunc) func() { return func() {} }

func TestASignInForOneNamespaceIsLookedAtInThatNamespace(t *testing.T) {
	b := &refuseAll{namespace: "shop"}
	got, err := scanOf(context.Background(), b, "dev", "shop", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scope != "shop" || !got.Partial || got.Found["loki"] == nil || got.Found["argo-rollouts"] == nil || len(got.Found) != 2 {
		t.Fatalf("%+v %v", got, got.Found)
	}
	if len(got.Notes) != 1 || got.Notes[0] != "Rubban may not list workloads and Services in all namespaces with this sign-in, so it looked in namespace shop and at the kinds the cluster serves. A product that runs elsewhere is not listed: add it from Everything else." {
		t.Fatalf("%q", got.Notes)
	}
	// The answer is about that namespace, so another one is looked at for itself.
	asked := len(b.asked)
	if _, err := scanOf(context.Background(), b, "dev", "shop", false); err != nil || len(b.asked) != asked {
		t.Fatalf("asked again: %v %v", b.asked[asked:], err)
	}
	other, err := scanOf(context.Background(), b, "dev", "billing", false)
	if err != nil || other.Scope != "" || other.Found["loki"] != nil || !strings.HasPrefix(other.Notes[0], "Rubban may not list workloads and Services with this sign-in") {
		t.Fatalf("%+v %v", other, err)
	}
	if again, _ := scanOf(context.Background(), b, "dev", "shop", false); again != got {
		t.Fatal("the first namespace's answer was lost")
	}
}

// hanging answers discovery at once and everything else never.
type hanging struct {
	refuseAll
	servicesOnly bool
}

func (h *hanging) ListObjects(ctx context.Context, _, _, _ string, _ server.ListOptions) (kobj.Obj, error) {
	<-ctx.Done()
	return nil, apierr.New("Request canceled", 499)
}

func (h *hanging) RawGet(ctx context.Context, _, _ string, _ server.RawOptions) (any, error) {
	if !h.servicesOnly {
		<-ctx.Done()
		return nil, apierr.New("Request canceled", 499)
	}
	return kobj.Obj{}, nil
}

func TestWhatDoesNotAnswerInTimeIsNamed(t *testing.T) {
	old := readTimeout
	readTimeout = 50 * time.Millisecond
	defer func() { readTimeout = old }()
	got, err := scanOf(context.Background(), &hanging{servicesOnly: true}, "dev", "", false)
	if err != nil || !got.Partial || !got.Unread || got.Found["argo-rollouts"] == nil || len(got.Notes) != 1 || got.Notes[0] != "Services did not answer in 0 s, so add-ons known by their Services may be missing." {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = scanOf(context.Background(), &hanging{}, "dev", "", false)
	if err != nil || len(got.Notes) != 1 || got.Notes[0] != "Services, Deployments, StatefulSets and DaemonSets did not answer in 0 s, so add-ons known by them may be missing." {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAnErrorOfTheWholeClusterIsAnErrorAndNotKept(t *testing.T) {
	answer := servertest.Fail("error: You must be logged in to the server (Unauthorized)")
	var mu sync.Mutex
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		mu.Lock()
		defer mu.Unlock()
		return answer
	})
	r := f.Get("/api/addons?context=dev")
	if r.Status != 502 || r.Value["code"] != "credentials" || r.Value["context"] != "dev" {
		t.Fatalf("expired credentials: %d %s", r.Status, r.Raw)
	}
	mu.Lock()
	answer = servertest.Fail("Unable to connect to the server: dial tcp 10.0.0.1:443: i/o timeout")
	mu.Unlock()
	if r = f.Get("/api/addons?context=dev"); r.Status != 502 || r.Value["code"] != nil {
		t.Fatalf("no cluster: %d %s", r.Status, r.Raw)
	}
	mu.Lock()
	answer = servertest.Out(kobj.Obj{"items": []any{}, "groups": []any{}, "resources": []any{}}, 0)
	mu.Unlock()
	if r = f.Get("/api/addons?context=dev"); r.Status != 200 {
		t.Fatalf("signed in again: %d %s", r.Status, r.Raw)
	}
}

// Without the live layer a list of workloads would come whole, so it is left out and the answer says so.
func TestWithoutTheLiveLayerWorkloadsAreNotRead(t *testing.T) {
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		if r, ok := servertest.DiscoveryOf(args, "certificates.cert-manager.io"); ok {
			return r
		}
		if servertest.HasArg(args, "services") {
			return servertest.Out(kobj.Obj{"items": []any{svc("m", "loki", labels{"app.kubernetes.io/name": "loki"}, nil, "http:3100")}}, 0)
		}
		return servertest.Fail("unexpected " + strings.Join(args, " "))
	})
	r := f.Get("/api/addons?context=dev")
	if !reflect.DeepEqual(foundIDs(r), []string{"loki", "cert-manager"}) || r.Value["partial"] != true || !strings.Contains(fmt.Sprint(r.Value["notes"]), "Workloads were not read") {
		t.Fatalf("%s", r.Raw)
	}
	commands := len(f.Commands())
	st := stateOf(f.B)
	st.mu.Lock()
	st.now = func() time.Time { return time.Now().Add(4 * time.Minute) }
	st.mu.Unlock()
	if f.Get("/api/addons?context=dev"); len(f.Commands()) != commands {
		t.Fatal("asking again would bring nothing new, and costs a kubectl per API group")
	}
}

func TestFoundIsNilWhenTheClusterCannotBeRead(t *testing.T) {
	f := servertest.NewArgs(t, func([]string, server.RunOptions) server.Result { return servertest.Fail("no") })
	if got := Found(context.Background(), f.B, "dev", ""); got != nil {
		t.Fatalf("%v", got)
	}
	if got := Found(context.Background(), &refuseAll{namespace: "shop"}, "dev", "shop"); !reflect.DeepEqual(got, map[string][]string{"loki": {"shop"}, "argo-rollouts": {}}) {
		t.Fatalf("%v", got)
	}
}

// A RabbitMQ from a plain manifest: neither its labels nor its name say so, only the container behind
// its port. Its console page finds it the same way.
func TestAServiceThatSaysNothingIsKnownByItsPods(t *testing.T) {
	api := cluster(t)
	pod := func(namespace, name, container, image string) {
		add(api, "Pod", namespace, name+"-0", labels{"app": name}, kobj.Obj{"spec": kobj.Obj{"containers": []any{kobj.Obj{"name": container, "image": image}}}})
	}
	addService(api, svc("web", "nginx", nil, labels{"app": "nginx"}, "management:15672"))
	pod("web", "nginx", "nginx", "nginx:1.29")
	addService(api, svc("web", "nothing-behind", nil, labels{"app": "gone"}, "management:15672"))
	addService(api, svc("web", "no-selector", nil, nil, "management:15672"))
	f := servertest.NewLive(t, api, nil)
	if r := f.Get("/api/addons?context=dev"); r.Status != 200 || len(foundIDs(r)) != 0 || r.Value["partial"] != false {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}

	addService(api, svc("msg", "mq", labels{"app": "mq"}, labels{"app": "mq"}, "amqp:5672", "management:15672"))
	pod("msg", "mq", "broker", "registry.example/library/rabbitmq:3.13-management")
	addService(api, svc("own", "events", nil, labels{"app": "events"}, "http:80:15672"))
	pod("own", "events", "rabbitmq", "registry.example/events:7")
	want := map[string]any{"evidence": []any{"Service events in own", "Service mq in msg"}, "namespaces": []any{"msg", "own"}, "version": "", "workloads": []any{}, "consoles": map[string]any{}}
	r := f.Get("/api/addons?context=dev&refresh=1")
	if !reflect.DeepEqual(r.Value["found"], map[string]any{"rabbitmq": want}) || r.Value["partial"] != false {
		t.Fatalf("%s", r.Raw)
	}

	api.Forbid("pods", true)
	r = f.Get("/api/addons?context=dev&refresh=1")
	if notes := fmt.Sprint(r.Value["notes"]); len(foundIDs(r)) != 0 || r.Value["partial"] != true || !strings.HasPrefix(notes, "[The pods behind Service ") || !strings.Contains(notes, " could not be read, so RabbitMQ may be missing: ") {
		t.Fatalf("%s", r.Raw)
	}

	// With one that says what it is there is nothing to look up.
	addService(api, svc("shop", "my-rabbit", nil, labels{"app": "r"}, "management:15672"))
	before := api.Count(func(request string) bool { return strings.Contains(request, "/pods") })
	r = f.Get("/api/addons?context=dev&refresh=1")
	if after := api.Count(func(request string) bool { return strings.Contains(request, "/pods") }); after != before || !reflect.DeepEqual(foundIDs(r), []string{"rabbitmq"}) || r.Value["partial"] != false {
		t.Fatalf("%d pod readings, %s", after-before, r.Raw)
	}
}
