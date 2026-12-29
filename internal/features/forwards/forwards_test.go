package forwards

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// fwdFakeChild stands in for one `kubectl port-forward` process.
type fwdFakeChild struct {
	args      []string
	hooks     server.ChildHooks
	mu        sync.Mutex
	killed    bool
	killCalls int
}

func (c *fwdFakeChild) Kill() {
	c.mu.Lock()
	c.killCalls++
	already := c.killed
	c.killed = true
	c.mu.Unlock()
	if !already {
		go c.hooks.Exited(-1)
	}
}

func (c *fwdFakeChild) wasKilled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.killed
}

// say writes to the child's stdout.
func (c *fwdFakeChild) say(text string) { c.hooks.Output(text) }

// exit ends the child on its own, as kubectl does when the connection to the pod is lost.
func (c *fwdFakeChild) exit(code int) { c.hooks.Exited(code) }

// fwdFakeSpawner records every child the forward code starts.
type fwdFakeSpawner struct {
	mu       sync.Mutex
	children []*fwdFakeChild
	command  string
}

func (s *fwdFakeSpawner) spawn(command string, args, env []string, hooks server.ChildHooks) (server.ChildProc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	child := &fwdFakeChild{args: args, hooks: hooks}
	s.children = append(s.children, child)
	s.command = command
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

// waitFor polls a condition for up to two seconds.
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
	stateOf(f.B).spawn = spawner.spawn
	return f, spawner
}

func TestForwardsBindLoopbackDetectReadinessPreventDuplicatePortsAndStop(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	body := map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18080, "remotePort": 80}
	created := f.Post("/api/forwards", body)
	if created.Status != 201 || created.Value["status"] != "starting" {
		t.Fatalf("create %d %v", created.Status, created.Value)
	}
	child := spawner.child(0)
	if !slices.Contains(child.args, "--address=127.0.0.1") || spawner.command != "test-kubectl" {
		t.Fatalf("spawn %s %v", spawner.command, child.args)
	}
	want := []string{"--context=dev", "--namespace=apps", "port-forward", "services/web", "18080:80", "--address=127.0.0.1"}
	if !reflect.DeepEqual(child.args, want) {
		t.Fatalf("args %v", child.args)
	}
	child.say("Forwarding from 127.0.0.1:18080 -> 80\n")
	list := f.Get("/api/forwards").Value["items"].([]any)
	if list[0].(map[string]any)["status"] != "ready" {
		t.Fatalf("list %v", list)
	}
	if r := f.Post("/api/forwards", body); r.Status != 409 {
		t.Fatalf("duplicate port %d", r.Status)
	}
	if r := f.Do("DELETE", "/api/forwards/"+created.Value["id"].(string), nil, nil); r.Status != 200 || r.Value["ok"] != true {
		t.Fatalf("delete %d %v", r.Status, r.Value)
	}
	if !child.wasKilled() {
		t.Fatal("kubectl was not killed")
	}
	if items := f.Get("/api/forwards").Value["items"].([]any); len(items) != 0 {
		t.Fatalf("after delete %v", items)
	}
	if r := f.Do("DELETE", "/api/forwards/"+created.Value["id"].(string), nil, nil); r.Status != 404 {
		t.Fatalf("second delete %d", r.Status)
	}
}

func TestForwardsLetKubectlChooseTheLocalPort(t *testing.T) {
	f, spawner := fwdFixture(t, func([]string, server.RunOptions) server.Result { return servertest.Out("", 0) })
	created := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "remotePort": 80})
	if created.Status != 201 {
		t.Fatalf("create %d %v", created.Status, created.Value)
	}
	child := spawner.child(spawner.count() - 1)
	if got := child.args[len(child.args)-3:]; !reflect.DeepEqual(got, []string{"services/web", ":80", "--address=127.0.0.1"}) {
		t.Fatalf("args %v", child.args)
	}
	child.say("Forwarding from 127.0.0.1:43123 -> 80\n")
	item := f.Get("/api/forwards").Value["items"].([]any)[0].(map[string]any)
	if item["localPort"] != 43123.0 || item["status"] != "ready" {
		t.Fatalf("item %v", item)
	}
	// Output that arrives in pieces is still recognised, and IPv6 loopback counts.
	other := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "remotePort": 8080})
	child2 := spawner.child(spawner.count() - 1)
	child2.say("Forwarding from [::1]:")
	child2.say("5555 -> 8080\n")
	items := f.Get("/api/forwards").Value["items"].([]any)
	if items[1].(map[string]any)["localPort"] != 5555.0 || other.Value["namespace"] != "" {
		t.Fatalf("pieces %v", items)
	}
}

func TestForwardsValidateAndReportFailures(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	good := map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "remotePort": 80}
	with := func(k string, v any) map[string]any {
		out := map[string]any{}
		for key, val := range good {
			out[key] = val
		}
		out[k] = v
		return out
	}
	for _, body := range []map[string]any{with("resource", "Services"), with("name", "-x"), with("remotePort", 0), with("remotePort", 70000), with("localPort", -1), with("namespace", "*"), with("context", "")} {
		if r := f.Post("/api/forwards", body); r.Status != 400 {
			t.Fatalf("%v: %d", body, r.Status)
		}
	}
	if spawner.count() != 0 {
		t.Fatal("invalid request started kubectl")
	}
	// A forward that exits with an error keeps kubectl's message.
	f.Post("/api/forwards", good)
	child := spawner.child(0)
	child.say("error: unable to forward port\n")
	child.exit(1)
	item := f.Get("/api/forwards").Value["items"].([]any)[0].(map[string]any)
	if item["status"] != "error" || !strings.Contains(item["error"].(string), "unable to forward port") {
		t.Fatalf("error item %v", item)
	}
	// A clean exit is a stopped forward.
	f.Post("/api/forwards", with("name", "other"))
	spawner.child(1).exit(0)
	if status := f.Get("/api/forwards").Value["items"].([]any)[1].(map[string]any)["status"]; status != "stopped" {
		t.Fatalf("status %v", status)
	}
	// An exit without output still says why.
	f.Post("/api/forwards", with("name", "silent"))
	spawner.child(2).exit(3)
	if msg := f.Get("/api/forwards").Value["items"].([]any)[2].(map[string]any)["error"]; msg != "kubectl port-forward exited with code 3" {
		t.Fatalf("message %v", msg)
	}
}

func TestForwardsStopWhenTheBackendCloses(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "pods", "name": "web", "localPort": 18081, "remotePort": 80})
	if spawner.count() != 1 {
		t.Fatal("forward not started")
	}
	_ = f.B.Close()
	fwdWaitFor(t, "kubectl to be killed", spawner.child(0).wasKilled)
	if _, err := stateOf(f.B).create(map[string]any{"context": "dev", "resource": "pods", "name": "web", "remotePort": 80}); apierr.StatusOf(err) != 503 {
		t.Fatalf("forward after close: %v", err)
	}
}

func TestForwardsNeedKubectl(t *testing.T) {
	f := servertest.NewArgs(t, nil)
	f.B.ForgetTool("kubectl")
	if r := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "web", "remotePort": 80}); r.Status != 503 {
		t.Fatalf("no kubectl %d", r.Status)
	}
}

func TestRealChildProcessOutputAndKill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	b := server.New(server.Options{DataDir: t.TempDir(), Runner: func(context.Context, string, []string, server.RunOptions) (server.Result, error) {
		return server.Result{}, nil
	}})
	t.Cleanup(func() { b.Close() })
	var mu sync.Mutex
	var output strings.Builder
	exited := make(chan int, 1)
	child, err := b.SpawnChild("/bin/sh", []string{"-c", "echo Forwarding from 127.0.0.1:7777 '->' 80; echo oops >&2; sleep 30"}, nil, server.ChildHooks{
		Output: func(chunk string) {
			mu.Lock()
			output.WriteString(chunk)
			mu.Unlock()
		},
		Exited: func(code int) { exited <- code },
	})
	if err != nil {
		t.Fatal(err)
	}
	fwdWaitFor(t, "output from both streams", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(output.String(), "7777") && strings.Contains(output.String(), "oops")
	})
	child.Kill()
	child.Kill() // once only
	select {
	case code := <-exited:
		if code == 0 {
			t.Fatalf("killed child exited %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}
	if _, err := b.SpawnChild("/nonexistent/kubectl", nil, nil, server.ChildHooks{}); err == nil {
		t.Fatal("missing program started")
	}
	if _, err := b.SpawnChild("/bin/sh", []string{"a\x00b"}, nil, server.ChildHooks{}); apierr.StatusOf(err) != 400 {
		t.Fatalf("NUL argument: %v", err)
	}
}

// --- persistence and self-healing ----------------------------------------------------------

func fwdFast(f *servertest.Fixture) *fwdState {
	s := stateOf(f.B)
	s.backoff = func(int) time.Duration { return time.Millisecond }
	s.portFree = func(int) bool { return true }
	return s
}

func fwdSavedList(t *testing.T, f *servertest.Fixture) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved []map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func fwdItem(t *testing.T, f *servertest.Fixture, id string) map[string]any {
	t.Helper()
	for _, it := range f.Get("/api/forwards").Value["items"].([]any) {
		if m := it.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("forward %s not listed", id)
	return nil
}

func TestForwardIsRestartedWithTheSameArgsAndLearnedPort(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	fwdFast(f)
	created := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "pods", "name": "db-0", "remotePort": 5432})
	id := created.Value["id"].(string)
	first := spawner.child(0)
	if !slices.Contains(first.args, ":5432") {
		t.Fatalf("first args %v", first.args)
	}
	first.say("Forwarding from 127.0.0.1:41234 -> 5432\n")
	fwdWaitFor(t, "the learned port to be saved", func() bool { s := fwdSavedList(t, f); return len(s) == 1 && s[0]["localPort"] == float64(41234) })
	first.say("error: lost connection to pod\n")
	first.exit(1)
	fwdWaitFor(t, "the respawn", func() bool { return spawner.count() == 2 })
	second := spawner.child(1)
	if want := []string{"--context=dev", "--namespace=apps", "port-forward", "pods/db-0", "41234:5432", "--address=127.0.0.1"}; !reflect.DeepEqual(second.args, want) {
		t.Fatalf("restart args %v", second.args)
	}
	second.say("Forwarding from 127.0.0.1:41234 -> 5432\n")
	item := fwdItem(t, f, id)
	if item["status"] != "ready" || item["restarts"] != float64(1) || item["localPort"] != float64(41234) || item["keep"] != true {
		t.Fatalf("%v", item)
	}
}

func TestForwardShowsTheErrorUntilItIsRestarted(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	s.backoff = func(int) time.Duration { return time.Hour }
	s.portFree = func(int) bool { return true }
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "pods", "name": "db-0", "localPort": 15432, "remotePort": 5432}).Value["id"].(string)
	child := spawner.child(0)
	child.say("Forwarding from 127.0.0.1:15432 -> 5432\n")
	child.say("E0101 portforward.go: lost connection to pod\n")
	child.exit(1)
	fwdWaitFor(t, "error status", func() bool { return fwdItem(t, f, id)["status"] == "error" })
	item := fwdItem(t, f, id)
	if item["lastError"] != "E0101 portforward.go: lost connection to pod" || item["retrying"] != true {
		t.Fatalf("%v", item)
	}
	// The user does not wait for the backoff.
	restarted := f.Post("/api/forwards/"+id+"/restart", nil)
	if restarted.Status != 200 || restarted.Value["status"] != "starting" || restarted.Value["restarts"] != float64(1) || restarted.Value["retrying"] != nil {
		t.Fatalf("restart %d %v", restarted.Status, restarted.Value)
	}
	if spawner.count() != 2 || !slices.Contains(spawner.child(1).args, "15432:5432") {
		t.Fatalf("children %d", spawner.count())
	}
	if f.Post("/api/forwards/nope/restart", nil).Status != 404 {
		t.Fatal("unknown forward")
	}
}

func TestForwardRestartKillsTheRunningChildFirst(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "localPort": 15433, "remotePort": 80}).Value["id"].(string)
	first := spawner.child(0)
	first.say("Forwarding from 127.0.0.1:15433 -> 80\n")
	if r := f.Post("/api/forwards/"+id+"/restart", nil); r.Status != 200 {
		t.Fatalf("%d %v", r.Status, r.Value)
	}
	if !first.wasKilled() || spawner.count() != 2 {
		t.Fatalf("killed=%v children=%d", first.wasKilled(), spawner.count())
	}
	// The old child's exit must not start a third one.
	time.Sleep(50 * time.Millisecond)
	if spawner.count() != 2 {
		t.Fatalf("children %d", spawner.count())
	}
}

func TestForwardGivesUpAfterTenConsecutiveFailures(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "localPort": 15434, "remotePort": 80}).Value["id"].(string)
	for i := 0; i < 10; i++ {
		fwdWaitFor(t, fmt.Sprintf("child %d", i), func() bool { return spawner.count() > i })
		spawner.child(i).say(fmt.Sprintf("failure %d\n", i))
		spawner.child(i).exit(1)
	}
	fwdWaitFor(t, "the final error", func() bool { item := fwdItem(t, f, id); return item["status"] == "error" && item["retrying"] == nil })
	time.Sleep(40 * time.Millisecond)
	item := fwdItem(t, f, id)
	if spawner.count() != 10 || item["lastError"] != "failure 9" || item["restarts"] != float64(9) {
		t.Fatalf("children=%d %v", spawner.count(), item)
	}
}

func TestForwardFailureCountResetsAfterAStableMinute(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "localPort": 15435, "remotePort": 80}).Value["id"].(string)
	s.mu.Lock()
	fw := s.findLocked(id)
	fw.fails = 8
	s.mu.Unlock()
	spawner.child(0).say("Forwarding from 127.0.0.1:15435 -> 80\n")
	s.mu.Lock()
	fw.readyAt = time.Now().Add(-2 * time.Minute)
	s.mu.Unlock()
	spawner.child(0).exit(1)
	fwdWaitFor(t, "a restart instead of giving up", func() bool { return spawner.count() == 2 })
	s.mu.Lock()
	fails := fw.fails
	s.mu.Unlock()
	if fails != 1 {
		t.Fatalf("fails %d", fails)
	}
}

func TestForwardBackoffDoublesUpToThirtySeconds(t *testing.T) {
	var got []time.Duration
	for n := 1; n <= 9; n++ {
		got = append(got, fwdBackoff(n))
	}
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30, 30}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("backoff %v", got)
		}
	}
}

func TestForwardsAreSavedRestoredAndForgotten(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18081, "remotePort": 80}).Value["id"].(string)
	saved := fwdSavedList(t, f)
	want := map[string]any{"id": id, "context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": float64(18081), "remotePort": float64(80)}
	if len(saved) != 1 || !reflect.DeepEqual(saved[0], want) {
		t.Fatalf("saved %v", saved)
	}
	// A console forward is never written.
	s := stateOf(f.B)
	if _, err := s.start(Spec{Context: "dev", Namespace: "apps", Resource: "services", Name: "console", RemotePort: 15672}, 0, false); err != nil {
		t.Fatal(err)
	}
	s.persist()
	if saved := fwdSavedList(t, f); len(saved) != 1 {
		t.Fatalf("console forward saved: %v", saved)
	}

	// A second run of Rubban in the same data folder restores the forward on its port.
	data, _ := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))
	g, spawner2 := fwdFixture(t, nil)
	fwdFast(g)
	_ = os.MkdirAll(g.B.DataDir(), 0o700)
	if err := os.WriteFile(filepath.Join(g.B.DataDir(), "forwards.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	stateOf(g.B).restore()
	if spawner2.count() != 1 || !reflect.DeepEqual(spawner2.child(0).args, []string{"--context=dev", "--namespace=apps", "port-forward", "services/web", "18081:80", "--address=127.0.0.1"}) {
		t.Fatalf("restore spawned %d", spawner2.count())
	}
	if item := fwdItem(t, g, id); item["keep"] != true || item["status"] != "starting" {
		t.Fatalf("%v", item)
	}
	if r := g.Do("DELETE", "/api/forwards/"+id, nil, nil); r.Status != 200 {
		t.Fatalf("%d", r.Status)
	}
	if saved := fwdSavedList(t, g); len(saved) != 0 {
		t.Fatalf("still saved: %v", saved)
	}
	_ = spawner
}

func TestForwardRestoreKeepsAForwardWhosePortIsBusy(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	s.portFree = func(port int) bool { return port != 5432 }
	s.backoff = func(int) time.Duration { return time.Hour }
	file := `[{"id":"aaaa","context":"dev","namespace":"apps","resource":"pods","name":"db-0","localPort":5432,"remotePort":5432},
	 {"id":"bbbb","context":"dev","namespace":"apps","resource":"pods","name":"web-0","localPort":8080,"remotePort":80},
	 {"id":"cccc","context":"dev --bad","namespace":"Apps","resource":"pods","name":"x","localPort":1,"remotePort":0}]`
	_ = os.MkdirAll(f.B.DataDir(), 0o700)
	if err := os.WriteFile(filepath.Join(f.B.DataDir(), "forwards.json"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	s.restore()
	busy := fwdItem(t, f, "aaaa")
	if busy["status"] != "error" || busy["lastError"] != "local port 5432 is in use" || busy["localPort"] != float64(5432) {
		t.Fatalf("%v", busy)
	}
	if spawner.count() != 1 || !slices.Contains(spawner.child(0).args, "8080:80") {
		t.Fatalf("only the free port may start, got %d", spawner.count())
	}
	if len(f.Get("/api/forwards").Value["items"].([]any)) != 2 {
		t.Fatal("an invalid saved entry must be skipped")
	}
}

func TestClosingTheBackendKeepsTheSavedForwards(t *testing.T) {
	f, _ := fwdFixture(t, nil)
	f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "localPort": 18082, "remotePort": 80})
	f.B.Close()
	if saved := fwdSavedList(t, f); len(saved) != 1 {
		t.Fatalf("saved %v", saved)
	}
}

func TestConcurrentForwardRestartsStartOnlyOneNewChild(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "resource": "pods", "name": "p", "localPort": 15440, "remotePort": 80}).Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:15440 -> 80\n")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f.Post("/api/forwards/"+id+"/restart", nil) }()
	}
	wg.Wait()
	time.Sleep(50 * time.Millisecond)
	alive := 0
	for i := 0; i < spawner.count(); i++ {
		if !spawner.child(i).wasKilled() {
			alive++
		}
	}
	if alive != 1 {
		t.Fatalf("%d kubectl children left running of %d started", alive, spawner.count())
	}
}

func TestConcurrentConsoleOpensShareOneKubectl(t *testing.T) {
	// Opening the same console twice at once (a double click, a re-mount) must not start a second
	// kubectl that nothing uses or stops.
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	spec := Spec{Context: "dev", Namespace: "mq", Resource: "services", Name: "orders", RemotePort: 15672}
	const callers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _ = s.ready(ctx, spec, nil)
		}()
	}
	close(start)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() >= 1 })
	time.Sleep(50 * time.Millisecond)
	spawner.child(0).say("Forwarding from 127.0.0.1:41234 -> 15672\n")
	wg.Wait()
	if n := spawner.count(); n != 1 {
		t.Fatalf("%d kubectl port-forwards for one console", n)
	}
}

// K1: a forward started before the context name came to mean another server is marked, not stopped;
// switching the kubeconfig back clears the mark, and restarting it reaches the new server and clears
// the mark too.
func TestForwardIsMarkedWhenItsContextNowMeansAnotherServer(t *testing.T) {
	var serverURL atomic.Value
	serverURL.Store("https://a")
	f, spawner := fwdFixture(t, func(args []string, _ server.RunOptions) server.Result {
		if len(args) >= 2 && args[0] == "config" && args[1] == "view" {
			return servertest.Out(fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[]}`, serverURL.Load()), 0)
		}
		return servertest.Out("", 0)
	})
	f.Get("/api/contexts")
	created := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18081, "remotePort": 80})
	id, _ := created.Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:18081 -> 80\n")
	f.Get("/api/contexts")
	if v := fwdItem(t, f, id); v["serverChanged"] != nil {
		t.Fatalf("nothing changed, yet %v", v)
	}
	serverURL.Store("https://b")
	f.Get("/api/contexts")
	if v := fwdItem(t, f, id); v["serverChanged"] != true || v["status"] != "ready" {
		t.Fatalf("the forward must keep running and be marked, got %v", v)
	}
	// The kubeconfig switched back: the forward reaches the server its name means again.
	serverURL.Store("https://a")
	f.Get("/api/contexts")
	if v := fwdItem(t, f, id); v["serverChanged"] != nil {
		t.Fatalf("back on the first server, the mark must go, got %v", v)
	}
	serverURL.Store("https://b")
	f.Get("/api/contexts")
	if v := fwdItem(t, f, id); v["serverChanged"] != true {
		t.Fatalf("moved away again, the mark must come back, got %v", v)
	}
	if r := f.Post("/api/forwards/"+id+"/restart", map[string]any{}); r.Status != 200 {
		t.Fatalf("restart %d %v", r.Status, r.Value)
	}
	if v := fwdItem(t, f, id); v["serverChanged"] != nil {
		t.Fatalf("a restarted forward reaches the new server, got %v", v)
	}
}

// T-036: a forward never heals onto another cluster by itself. When its kubectl dies after the
// context name came to mean another server, it is held in an error state with the mark until the
// user restarts it; forwards restored at start go back only onto the server they were started on.
func TestForwardDoesNotHealOntoAnotherServer(t *testing.T) {
	var serverURL atomic.Value
	serverURL.Store("https://a")
	handler := func(args []string, _ server.RunOptions) server.Result {
		if len(args) >= 2 && args[0] == "config" && args[1] == "view" {
			return servertest.Out(fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[]}`, serverURL.Load()), 0)
		}
		return servertest.Out("", 0)
	}
	f, spawner := fwdFixture(t, handler)
	fwdFast(f)
	f.Get("/api/contexts")
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18082, "remotePort": 80}).Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:18082 -> 80\n")
	saved := fwdSavedList(t, f)
	if len(saved) != 1 || saved[0]["server"] == nil || saved[0]["server"] == "" {
		t.Fatalf("the server the forward was started on is not recorded: %v", saved)
	}

	// A connection drop on the same server heals as before.
	spawner.child(0).exit(1)
	fwdWaitFor(t, "the restart on the same server", func() bool { return spawner.count() == 2 })
	spawner.child(1).say("Forwarding from 127.0.0.1:18082 -> 80\n")

	serverURL.Store("https://b")
	f.Get("/api/contexts")
	spawner.child(1).exit(1)
	time.Sleep(50 * time.Millisecond) // several backoffs of 1 ms
	if n := spawner.count(); n != 2 {
		t.Fatalf("the forward healed onto the other server: %d kubectl runs", n)
	}
	v := fwdItem(t, f, id)
	if v["status"] != "error" || v["serverChanged"] != true || v["retrying"] != nil || !strings.Contains(fmt.Sprint(v["error"]), "now points at another cluster") {
		t.Fatalf("held forward: %v", v)
	}

	// Rubban starts again with the kubeconfig still on b: the forward is listed, not started.
	data, _ := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))
	g, spawner2 := fwdFixture(t, handler)
	fwdFast(g)
	_ = os.MkdirAll(g.B.DataDir(), 0o700)
	if err := os.WriteFile(filepath.Join(g.B.DataDir(), "forwards.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	stateOf(g.B).restore()
	if spawner2.count() != 0 {
		t.Fatalf("restored onto the other server: %d kubectl runs", spawner2.count())
	}
	if v := fwdItem(t, g, id); v["status"] != "error" || v["serverChanged"] != true {
		t.Fatalf("restored forward: %v", v)
	}
	// Back on a, a restart of Rubban restores it.
	serverURL.Store("https://a")
	h, spawner3 := fwdFixture(t, handler)
	fwdFast(h)
	_ = os.MkdirAll(h.B.DataDir(), 0o700)
	_ = os.WriteFile(filepath.Join(h.B.DataDir(), "forwards.json"), data, 0o600)
	stateOf(h.B).restore()
	if spawner3.count() != 1 {
		t.Fatalf("not restored on its own server: %d kubectl runs", spawner3.count())
	}

	// The user's Restart is the explicit choice: it connects to b and the mark goes.
	serverURL.Store("https://b")
	if r := f.Post("/api/forwards/"+id+"/restart", map[string]any{}); r.Status != 200 {
		t.Fatalf("restart %d %v", r.Status, r.Value)
	}
	if spawner.count() != 3 {
		t.Fatalf("restart ran kubectl %d times in all", spawner.count())
	}
	if v := fwdItem(t, f, id); v["serverChanged"] != nil || v["status"] != "starting" {
		t.Fatalf("after Restart: %v", v)
	}
}

// A held forward starts again by itself when its context name points back at the server it was
// started on (the same server, so nothing heals onto another cluster), and one whose name left the
// kubeconfig says so instead of "another cluster". A restored forward held at start does the same.
func TestHeldForwardResumesWhenItsContextPointsBack(t *testing.T) {
	var serverURL atomic.Value
	serverURL.Store("https://a")
	handler := func(args []string, _ server.RunOptions) server.Result {
		if len(args) >= 2 && args[0] == "config" && args[1] == "view" {
			if serverURL.Load() == "" {
				return servertest.Out(`{"contexts":[],"clusters":[],"users":[]}`, 0)
			}
			return servertest.Out(fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[]}`, serverURL.Load()), 0)
		}
		return servertest.Out("", 0)
	}
	f, spawner := fwdFixture(t, handler)
	fwdFast(f)
	f.Get("/api/contexts")
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18083, "remotePort": 80}).Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:18083 -> 80\n")

	serverURL.Store("https://b")
	f.Get("/api/contexts")
	spawner.child(0).exit(1)
	time.Sleep(50 * time.Millisecond)
	if v := fwdItem(t, f, id); v["status"] != "error" || spawner.count() != 1 {
		t.Fatalf("held on b: %v, %d runs", v, spawner.count())
	}
	// The name leaves the kubeconfig: still held, and the message says why.
	serverURL.Store("")
	f.Get("/api/contexts")
	fwdWaitFor(t, "the gone message", func() bool {
		return strings.Contains(fmt.Sprint(fwdItem(t, f, id)["error"]), "is no longer in the kubeconfig")
	})
	if spawner.count() != 1 {
		t.Fatalf("started while its name is gone: %d runs", spawner.count())
	}
	// Back on a: it starts again by itself, unmarked.
	serverURL.Store("https://a")
	f.Get("/api/contexts")
	fwdWaitFor(t, "the restart on its own server", func() bool { return spawner.count() == 2 })
	if v := fwdItem(t, f, id); v["status"] != "starting" || v["serverChanged"] != nil || v["error"] != nil {
		t.Fatalf("resumed forward: %v", v)
	}

	// Restored at start while the name means b, then pointed back at a: started without a Restart.
	data, _ := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))
	serverURL.Store("https://b")
	g, spawner2 := fwdFixture(t, handler)
	fwdFast(g)
	_ = os.MkdirAll(g.B.DataDir(), 0o700)
	_ = os.WriteFile(filepath.Join(g.B.DataDir(), "forwards.json"), data, 0o600)
	stateOf(g.B).restore()
	if spawner2.count() != 0 {
		t.Fatalf("restored onto b: %d runs", spawner2.count())
	}
	serverURL.Store("https://a")
	g.Get("/api/contexts")
	fwdWaitFor(t, "the restored forward on its own server", func() bool { return spawner2.count() == 1 })
}

// fwdContexts answers `kubectl config view` with the context "dev" on the server in url: "" is a
// kubeconfig without the name, "unreadable" one kubectl cannot load.
func fwdContexts(url *atomic.Value) func([]string, server.RunOptions) server.Result {
	return func(args []string, _ server.RunOptions) server.Result {
		if len(args) < 2 || args[0] != "config" || args[1] != "view" {
			return servertest.Out("", 0)
		}
		switch at := url.Load(); at {
		case "unreadable":
			return servertest.Fail("error: error loading config file: yaml: line 3: mapping values are not allowed in this context")
		case "":
			return servertest.Out(`{"contexts":[],"clusters":[],"users":[]}`, 0)
		default:
			return servertest.Out(fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[]}`, at), 0)
		}
	}
}

// fwdRestored starts Rubban on a data folder that already holds a forwards.json.
func fwdRestored(t *testing.T, saved []byte, handler func([]string, server.RunOptions) server.Result) (*servertest.Fixture, *fwdFakeSpawner) {
	t.Helper()
	f, spawner := fwdFixture(t, handler)
	fwdFast(f)
	_ = os.MkdirAll(f.B.DataDir(), 0o700)
	if err := os.WriteFile(filepath.Join(f.B.DataDir(), "forwards.json"), saved, 0o600); err != nil {
		t.Fatal(err)
	}
	stateOf(f.B).restore()
	return f, spawner
}

// When the kubeconfig cannot be read at start, nobody knows where the name leads: a saved forward
// waits and starts by itself once its name is known to mean its own server. A forward saved before
// Rubban kept the server is started as it always was.
func TestRestoreHoldsAForwardWhoseServerCannotBeRead(t *testing.T) {
	var url atomic.Value
	url.Store("https://a")
	f, _ := fwdFixture(t, fwdContexts(&url))
	fwdFast(f)
	f.Get("/api/contexts")
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18084, "remotePort": 80}).Value["id"].(string)
	saved, _ := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))

	url.Store("unreadable")
	g, spawner := fwdRestored(t, saved, fwdContexts(&url))
	v := fwdItem(t, g, id)
	if spawner.count() != 0 || v["status"] != "error" || v["serverChanged"] != nil || !strings.Contains(fmt.Sprint(v["error"]), "The kubeconfig could not be read") {
		t.Fatalf("unknown server: %d kubectl runs, %v", spawner.count(), v)
	}
	url.Store("https://b")
	g.Get("/api/contexts")
	fwdWaitFor(t, "the message for the other cluster", func() bool {
		return strings.Contains(fmt.Sprint(fwdItem(t, g, id)["error"]), "now points at another cluster")
	})
	if spawner.count() != 0 {
		t.Fatalf("started on the other cluster: %d kubectl runs", spawner.count())
	}
	url.Store("https://a")
	g.Get("/api/contexts")
	fwdWaitFor(t, "the forward on its own cluster", func() bool { return spawner.count() == 1 })

	url.Store("unreadable")
	old := `[{"id":"aaaa","context":"dev","namespace":"apps","resource":"services","name":"web","localPort":18085,"remotePort":80}]`
	if _, spawner := fwdRestored(t, []byte(old), fwdContexts(&url)); spawner.count() != 1 {
		t.Fatalf("a forward saved without its server: %d kubectl runs", spawner.count())
	}
}

// Restart on a moved forward is the user's choice of the new cluster, and the next start of Rubban
// keeps to it.
func TestAForwardRestartedOnAnotherClusterIsRestoredThere(t *testing.T) {
	var url atomic.Value
	url.Store("https://a")
	f, spawner := fwdFixture(t, fwdContexts(&url))
	fwdFast(f)
	f.Get("/api/contexts")
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "apps", "resource": "services", "name": "web", "localPort": 18086, "remotePort": 80}).Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:18086 -> 80\n")
	url.Store("https://b")
	f.Get("/api/contexts")
	if r := f.Post("/api/forwards/"+id+"/restart", map[string]any{}); r.Status != 200 {
		t.Fatalf("restart %d %v", r.Status, r.Value)
	}
	saved, _ := os.ReadFile(filepath.Join(f.B.DataDir(), "forwards.json"))
	if _, spawner := fwdRestored(t, saved, fwdContexts(&url)); spawner.count() != 1 {
		t.Fatalf("restored on the cluster of the Restart: %d kubectl runs", spawner.count())
	}
}
