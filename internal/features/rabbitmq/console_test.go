package rabbitmq

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// The console tests drive /api/rabbitmq/open with a fake `kubectl port-forward`; the forwards
// package has the same fake for its own tests.

type fwdFakeChild struct {
	args   []string
	hooks  server.ChildHooks
	mu     sync.Mutex
	killed bool
}

func (c *fwdFakeChild) Kill() {
	c.mu.Lock()
	already := c.killed
	c.killed = true
	c.mu.Unlock()
	if !already {
		go c.hooks.Exited(-1)
	}
}

// say writes to the child's stdout.
func (c *fwdFakeChild) say(text string) { c.hooks.Output(text) }

// exit ends the child on its own, as kubectl does when the connection to the pod is lost.
func (c *fwdFakeChild) exit(code int) { c.hooks.Exited(code) }

type fwdFakeSpawner struct {
	mu       sync.Mutex
	children []*fwdFakeChild
}

func (s *fwdFakeSpawner) spawn(command string, args, env []string, hooks server.ChildHooks) (server.ChildProc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	child := &fwdFakeChild{args: args, hooks: hooks}
	s.children = append(s.children, child)
	return child, nil
}

func (s *fwdFakeSpawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.children)
}

func (s *fwdFakeSpawner) child(i int) *fwdFakeChild {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.children[i]
}

// fwdWaitFor polls a condition for up to three seconds.
func fwdWaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fwdFixture(t *testing.T, handler func(args []string, opts server.RunOptions) server.Result) (*servertest.Fixture, *fwdFakeSpawner) {
	t.Helper()
	f := servertest.NewArgs(t, handler)
	spawner := &fwdFakeSpawner{}
	forwards.UseSpawner(f.B, spawner.spawn)
	return f, spawner
}

func embedPortOf(t *testing.T, rawURL string) int {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestEmbeddedConsoleOutlivesItsPortForward(t *testing.T) {
	services := kobj.Obj{"items": []any{kobj.Obj{"metadata": kobj.Obj{"name": "orders", "namespace": "mq"}, "spec": kobj.Obj{"selector": kobj.Obj{"app": "orders"}, "ports": []any{kobj.Obj{"name": "management", "port": 15672}}}}}}
	mqPod := kobj.Obj{"metadata": kobj.Obj{"name": "orders-0", "namespace": "mq", "labels": kobj.Obj{"app": "orders"}}, "spec": kobj.Obj{"containers": []any{kobj.Obj{"name": "rabbitmq", "image": "rabbitmq:4.1-management"}}}, "status": kobj.Obj{"phase": "Running", "conditions": []any{kobj.Obj{"type": "Ready", "status": "True"}}}}
	f, spawner := fwdFixture(t, func(args []string, _ server.RunOptions) server.Result {
		switch {
		case args[0] == "get" && args[1] == "services":
			return servertest.Out(services, 0)
		case args[0] == "get" && args[1] == "pods":
			return servertest.Out(kobj.Obj{"items": []any{mqPod}}, 0)
		}
		return servertest.Out(kobj.Obj{"items": []any{}}, 0)
	})
	// Stands in for the management console at the forward's local port.
	var mu sync.Mutex
	hits := 0
	mgmt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if r.Method != http.MethodHead { // the question whether the tunnel answers
			hits++
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(mgmt.Close)
	mgmtPort := embedPortOf(t, mgmt.URL)
	ready := func(c *fwdFakeChild) { c.say(fmt.Sprintf("Forwarding from 127.0.0.1:%d -> 15672\n", mgmtPort)) }
	hitCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return hits
	}

	opening := make(chan servertest.Response, 1)
	go func() {
		opening <- f.Post("/api/rabbitmq/open", map[string]any{"context": "dev", "namespace": "mq", "service": "orders"})
	}()
	fwdWaitFor(t, "kubectl port-forward started", func() bool { return spawner.count() == 1 })
	ready(spawner.child(0))
	opened := <-opening
	if opened.Status != 200 {
		t.Fatalf("open %d %v", opened.Status, opened.Value)
	}
	consoleURL := opened.Value["url"].(string)
	if opened.Value["origin"] != strings.TrimSuffix(consoleURL, "/") || opened.Value["localPort"] != float64(mgmtPort) {
		t.Fatalf("opened %v", opened.Value)
	}
	get := func() int {
		res, err := http.Get(consoleURL + "api/overview")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if get() != 200 || hitCount() != 1 {
		t.Fatalf("first poll hits=%d", hitCount())
	}

	// kubectl gives up ("lost connection to pod"). The console's next poll restarts the forward and
	// is answered once it is ready; the proxy's port, the iframe's origin, is unchanged.
	spawner.child(0).say("error: lost connection to pod\n")
	spawner.child(0).exit(1)
	polled := make(chan int, 1)
	go func() { polled <- get() }()
	fwdWaitFor(t, "kubectl port-forward restarted", func() bool { return spawner.count() == 2 })
	if got := spawner.child(1).args; !reflect.DeepEqual(got[len(got)-3:], []string{"services/orders", ":15672", "--address=127.0.0.1"}) {
		t.Fatalf("restart args %v", got)
	}
	ready(spawner.child(1))
	if status := <-polled; status != 200 || hitCount() != 2 {
		t.Fatalf("restarted poll status=%d hits=%d", status, hitCount())
	}
	items := f.Get("/api/forwards").Value["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("forwards %v", items)
	}
	forward := items[0].(map[string]any)
	if forward["status"] != "ready" || fmt.Sprintf("http://127.0.0.1:%d/", int(forward["embedPort"].(float64))) != consoleURL {
		t.Fatalf("forward %v", forward)
	}
	// Opening the console again reuses the proxy and the restarted forward.
	reopened := f.Post("/api/rabbitmq/open", map[string]any{"context": "dev", "namespace": "mq", "service": "orders"})
	if reopened.Value["url"] != consoleURL || reopened.Value["forwardId"] != forward["id"] || spawner.count() != 2 {
		t.Fatalf("reopened %v children=%d", reopened.Value, spawner.count())
	}

	// Stopping the forward from Port Forwarding closes the console with it.
	if r := f.Do("DELETE", "/api/forwards/"+forward["id"].(string), nil, nil); r.Status != 200 {
		t.Fatalf("delete %d", r.Status)
	}
	if res, err := http.Get(consoleURL + "api/overview"); err == nil {
		res.Body.Close()
		t.Fatalf("console still answers with %d", res.StatusCode)
	}
}

func TestEmbeddedConsoleReportsAForwardThatDoesNotStart(t *testing.T) {
	services := kobj.Obj{"items": []any{kobj.Obj{"metadata": kobj.Obj{"name": "orders", "namespace": "mq"}, "spec": kobj.Obj{"selector": kobj.Obj{"app": "orders"}, "ports": []any{kobj.Obj{"name": "management", "port": 15672}}}}}}
	f, spawner := fwdFixture(t, func(args []string, _ server.RunOptions) server.Result {
		if args[0] == "get" && args[1] == "services" {
			return servertest.Out(services, 0)
		}
		return servertest.Out(kobj.Obj{"items": []any{}}, 0)
	})
	opening := make(chan servertest.Response, 1)
	go func() {
		opening <- f.Post("/api/rabbitmq/open", map[string]any{"context": "dev", "namespace": "mq", "service": "orders"})
	}()
	fwdWaitFor(t, "kubectl port-forward started", func() bool { return spawner.count() == 1 })
	spawner.child(0).say("error: pods \"orders-0\" not found\nsecond line\n")
	spawner.child(0).exit(1)
	r := <-opening
	if r.Status != 502 || !strings.Contains(r.Value["error"].(string), `did not start: error: pods "orders-0" not found`) || strings.Contains(r.Value["error"].(string), "second line") {
		t.Fatalf("open %d %v", r.Status, r.Value)
	}
	// The failed forward does not linger in Port Forwarding.
	if items := f.Get("/api/forwards").Value["items"].([]any); len(items) != 0 {
		t.Fatalf("lingering %v", items)
	}
}
