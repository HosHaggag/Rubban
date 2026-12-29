package forwards

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

var consoleTestSpec = ConsoleSpec{Spec: Spec{Context: "dev", Namespace: "mq", Resource: "services", Name: "orders", RemotePort: 15672}, Scheme: "http"}

// consoleUpstream stands in for the console behind the tunnel: it answers what it was asked.
func consoleUpstream(t *testing.T) int {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, "%s %s", r.Method, r.RequestURI)
	}))
	t.Cleanup(upstream.Close)
	return embedPortOf(t, upstream.URL)
}

// up is kubectl saying that the tunnel ends at this port of the test.
func (c *fwdFakeChild) up(port int) {
	c.say(fmt.Sprintf("Forwarding from 127.0.0.1:%d -> 15672\n", port))
}

type consoleResult struct {
	Opened
	err error
}

func consoleOpen(f *servertest.Fixture, ctx context.Context, spec ConsoleSpec) chan consoleResult {
	done := make(chan consoleResult, 1)
	go func() { o, err := OpenEmbedded(f.B, ctx, spec); done <- consoleResult{o, err} }()
	return done
}

// consoleOpened opens the test's console through the spawner's next kubectl.
func consoleOpened(t *testing.T, f *servertest.Fixture, spawner *fwdFakeSpawner, port int) Opened {
	t.Helper()
	n := spawner.count()
	opening := consoleOpen(f, context.Background(), consoleTestSpec)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() == n+1 })
	spawner.child(n).up(port)
	r := <-opening
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r.Opened
}

// The console of a service the user already forwards goes through that forward. When its kubectl
// dies the console gets a kubectl of its own, and the user's forward stays listed and comes back on
// its local port by itself. Closing the console leaves it alone too.
func TestAConsoleLeavesTheUsersOwnForwardAlone(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "mq", "resource": "services", "name": "orders", "localPort": 15672, "remotePort": 15672}).Value["id"].(string)
	spawner.child(0).up(15672)
	opened := <-consoleOpen(f, context.Background(), consoleTestSpec)
	if opened.err != nil || opened.ForwardID != id || spawner.count() != 1 {
		t.Fatalf("opened %+v, %d kubectl runs", opened, spawner.count())
	}
	if r := f.Do("DELETE", fmt.Sprintf("/api/consoles/%d", opened.EmbedPort), nil, nil); r.Status != 200 || spawner.child(0).wasKilled() {
		t.Fatalf("close %d, the user's kubectl killed: %v", r.Status, spawner.child(0).wasKilled())
	}
	opened = <-consoleOpen(f, context.Background(), consoleTestSpec)

	s.mu.Lock()
	s.backoff = nil // the user's forward waits its real second, so the console is first
	s.consolePause = func(int) time.Duration { return 0 }
	s.mu.Unlock()
	spawner.child(0).exit(1)
	fwdWaitFor(t, "the console's own kubectl", func() bool { return spawner.count() == 2 })
	spawner.child(1).up(41234)
	if v := fwdItem(t, f, id); v["keep"] != true || v["retrying"] != true {
		t.Fatalf("the user's forward after the drop: %v", v)
	}
	fwdWaitFor(t, "the user's forward to come back", func() bool { return spawner.count() == 3 })
	if args := spawner.child(2).args; args[len(args)-2] != "15672:15672" {
		t.Fatalf("came back with %v", args)
	}
	fwdWaitFor(t, "the console's forward in the list", func() bool {
		return slices.ContainsFunc(f.Get("/api/forwards").Value["items"].([]any), func(it any) bool {
			m := it.(map[string]any)
			return m["id"] != id && m["embedPort"] == float64(opened.EmbedPort) && m["localPort"] == 41234.0
		})
	})
}

// A console that is being used gets its tunnel back without being asked. While that fails, every
// request shares the one start, which pauses longer after each failure, and is answered in the end.
func TestAConsoleGetsItsTunnelBack(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	var mu sync.Mutex
	var pauses []int
	s.consolePause = func(failures int) time.Duration {
		mu.Lock()
		defer mu.Unlock()
		pauses = append(pauses, failures)
		return time.Duration(min(failures, 1)) * 20 * time.Millisecond
	}
	s.consoleWait = 2 * time.Second
	port := consoleUpstream(t)
	opened := consoleOpened(t, f, spawner, port)
	s.mu.Lock()
	s.consoles[0].forward.readyAt = time.Now().Add(-time.Minute) // it held for a while
	s.mu.Unlock()

	spawner.child(0).say("error: lost connection to pod\n")
	spawner.child(0).exit(1)
	fwdWaitFor(t, "a kubectl nobody asked for", func() bool { return spawner.count() == 2 })
	// Four requests while two starts fail and the third succeeds.
	type answer struct {
		status int
		text   string
	}
	answers := make(chan answer, 4)
	ask := func() {
		res, body := embedTestGet(t, opened.Origin+"/api/overview", nil)
		answers <- answer{res.StatusCode, body}
	}
	go ask()
	go ask()
	time.Sleep(50 * time.Millisecond)
	spawner.child(1).say("error: pod is not running\n")
	spawner.child(1).exit(1)
	for range 2 {
		if a := <-answers; a.status != 503 || !strings.Contains(a.text, "pod is not running") {
			t.Fatalf("while the start fails: %d %q", a.status, a.text)
		}
	}
	fwdWaitFor(t, "the next start", func() bool { return spawner.count() == 3 })
	for _, it := range f.Get("/api/forwards").Value["items"].([]any) {
		if m := it.(map[string]any); m["embedPort"] == float64(opened.EmbedPort) && !strings.Contains(fmt.Sprint(m["lastError"]), "pod is not running") {
			t.Fatalf("Port Forwarding does not say why: %v", m)
		}
	}
	go ask()
	go ask()
	time.Sleep(50 * time.Millisecond)
	spawner.child(2).up(port)
	for range 2 {
		if a := <-answers; a.status != 200 || a.text != "GET /api/overview" {
			t.Fatalf("after the start: %d %q", a.status, a.text)
		}
	}
	if n := spawner.count(); n != 3 {
		t.Fatalf("%d kubectl runs", n)
	}
	if items := f.Get("/api/forwards").Value["items"].([]any); len(items) != 1 {
		t.Fatalf("the dead forward is still listed: %v", items)
	}
	mu.Lock()
	if fmt.Sprint(pauses) != "[0 1]" {
		t.Fatalf("pauses after %v failures", pauses)
	}
	mu.Unlock()

	// Nobody looked at it for a while: it waits to be asked.
	s.mu.Lock()
	s.consoles[0].used = time.Now().Add(-consoleIdle)
	s.mu.Unlock()
	spawner.child(2).exit(1)
	time.Sleep(80 * time.Millisecond)
	if n := spawner.count(); n != 3 {
		t.Fatalf("a console nobody uses started kubectl: %d runs", n)
	}
	go ask()
	fwdWaitFor(t, "the start a request asks for", func() bool { return spawner.count() == 4 })
	spawner.child(3).up(port)
	if a := <-answers; a.status != 200 {
		t.Fatalf("asked again: %d %q", a.status, a.text)
	}
}

func TestConsolePauseDoublesUpToTenSeconds(t *testing.T) {
	var got []string
	for n := range 8 {
		got = append(got, consolePause(n).String())
	}
	if want := "0s 1s 2s 4s 8s 10s 10s 10s"; strings.Join(got, " ") != want {
		t.Fatalf("pauses %v", got)
	}
}

// A request does not wait for the tunnel without end.
func TestARequestWaitsForTheTunnelOnlySoLong(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	s.consolePause = func(int) time.Duration { return 0 }
	s.consoleWait = 100 * time.Millisecond
	opened := consoleOpened(t, f, spawner, consoleUpstream(t))
	spawner.child(0).say("error: lost connection to pod\n")
	spawner.child(0).exit(1)
	start := time.Now()
	res, body := embedTestGet(t, opened.Origin+"/api/overview", nil)
	if took := time.Since(start); res.StatusCode != 503 || took > 2*time.Second || !strings.Contains(body, "services/orders:15672 is being started again (error: lost connection to pod)") {
		t.Fatalf("%d after %v: %q", res.StatusCode, took, body)
	}
	if spawner.count() != 2 {
		t.Fatalf("%d kubectl runs", spawner.count())
	}
}

// A console belongs to the cluster its context meant when it was opened. When the name moves, its
// tunnel is not started again and its login is not read; opening it again makes another console on
// the new cluster and closes the old one. When the name comes back, the console does too.
func TestAConsoleNeverFollowsItsContextToAnotherCluster(t *testing.T) {
	var url atomic.Value
	url.Store("https://a")
	f, spawner := fwdFixture(t, fwdContexts(&url))
	s := stateOf(f.B)
	s.consolePause = func(int) time.Duration { return 0 }
	f.Get("/api/contexts")
	port := consoleUpstream(t)
	reads := 0
	spec := consoleTestSpec
	spec.Credentials = func(context.Context) (any, error) { reads++; return map[string]string{"username": "u"}, nil }
	opening := consoleOpen(f, context.Background(), spec)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() == 1 })
	spawner.child(0).up(port)
	first := <-opening
	if first.err != nil {
		t.Fatal(first.err)
	}
	login := func() int {
		res, _ := embedTestGet(t, first.Origin+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": embedTokenOf(t, first.Origin)})
		return res.StatusCode
	}

	route := fmt.Sprintf("/api/consoles/%d/credentials", first.EmbedPort)
	if r := f.Post(route, nil); r.Status != 200 || r.Value["username"] != "u" || reads != 1 {
		t.Fatalf("the login for its Details: %d %s", r.Status, r.Raw)
	}
	reads = 0

	url.Store("https://b")
	f.Get("/api/contexts")
	if r := f.Post(route, nil); r.Status != 409 || reads != 0 || !strings.Contains(fmt.Sprint(r.Value["error"]), "now points at another cluster") {
		t.Fatalf("the login of the other cluster for its Details: %d %s, %d reads", r.Status, r.Raw, reads)
	}
	// Still connected to the first cluster: it goes on, marked, but asks no Secret of the second.
	if res, _ := embedTestGet(t, first.Origin+"/api/overview", nil); res.StatusCode != 200 {
		t.Fatalf("still connected: %d", res.StatusCode)
	}
	if status := login(); status == 200 || reads != 0 {
		t.Fatalf("the login of the other cluster was read: %d, %d reads", status, reads)
	}
	spawner.child(0).exit(1)
	res, body := embedTestGet(t, first.Origin+"/api/overview", nil)
	if res.StatusCode != 503 || !strings.Contains(body, "“dev” now points at another cluster than the one this console was opened on") {
		t.Fatalf("after the drop: %d %q", res.StatusCode, body)
	}
	if n := spawner.count(); n != 1 {
		t.Fatalf("the console went to the other cluster: %d kubectl runs", n)
	}
	if v := fwdItem(t, f, first.ForwardID); v["serverChanged"] != true || v["embedPort"] != float64(first.EmbedPort) {
		t.Fatalf("the console's forward: %v", v)
	}

	// The name comes back: so does the console.
	url.Store("https://a")
	f.Get("/api/contexts")
	answered := make(chan int, 1)
	go func() { res, _ := embedTestGet(t, first.Origin+"/api/overview", nil); answered <- res.StatusCode }()
	fwdWaitFor(t, "a kubectl on its own cluster", func() bool { return spawner.count() == 2 })
	spawner.child(1).up(port)
	if status := <-answered; status != 200 {
		t.Fatalf("back on its own cluster: %d", status)
	}

	// Moved again and opened again: a console of the new cluster, with an address of its own.
	url.Store("https://b")
	f.Get("/api/contexts")
	opening = consoleOpen(f, context.Background(), spec)
	fwdWaitFor(t, "a kubectl for the new console", func() bool { return spawner.count() == 3 })
	spawner.child(2).up(port)
	second := <-opening
	if second.err != nil || second.EmbedPort == first.EmbedPort {
		t.Fatalf("opened again: %+v", second)
	}
	fwdWaitFor(t, "the old console to close", func() bool {
		return spawner.child(1).wasKilled() && len(f.Get("/api/forwards").Value["items"].([]any)) == 1
	})
	if res, err := http.Get(first.Origin + "/"); err == nil {
		res.Body.Close()
		t.Fatalf("the old console still answers: %d", res.StatusCode)
	}
}

// Leaving the page while a console opens must not take the tunnel away from another request for the
// same console.
func TestAnAbortedOpenDoesNotStopTheOneBesideIt(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	aborted := consoleOpen(f, ctx, consoleTestSpec)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() == 1 })
	other := consoleOpen(f, context.Background(), consoleTestSpec)
	cancel()
	if r := <-aborted; r.err == nil {
		t.Fatal("an aborted open answered")
	}
	spawner.child(0).up(consoleUpstream(t))
	if r := <-other; r.err != nil || spawner.child(0).wasKilled() || spawner.count() != 1 {
		t.Fatalf("the other one: %v, killed %v, %d kubectl runs", r.err, spawner.child(0).wasKilled(), spawner.count())
	}
}

// Two consoles of one service with different rules do not share a proxy.
func TestConsolesWithOtherRulesAreOtherConsoles(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	first := consoleOpened(t, f, spawner, consoleUpstream(t))
	spec := consoleTestSpec
	spec.ReadOnly, spec.Paths = true, []string{"/ui/"}
	second := <-consoleOpen(f, context.Background(), spec)
	if second.err != nil || second.EmbedPort == first.EmbedPort || second.ForwardID != first.ForwardID || spawner.count() != 1 {
		t.Fatalf("first %+v, second %+v, %d kubectl runs", first, second, spawner.count())
	}
	if res, _ := embedTestGet(t, second.Origin+"/api/overview", nil); res.StatusCode != 403 {
		t.Fatalf("outside the paths: %d", res.StatusCode)
	}
	if res, _ := embedTestGet(t, first.Origin+"/api/overview", nil); res.StatusCode != 200 {
		t.Fatalf("the console without rules: %d", res.StatusCode)
	}
}

func TestClosingAConsoleStopsItsTunnel(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	opened := consoleOpened(t, f, spawner, consoleUpstream(t))
	for route, want := range map[string]int{"/api/consoles/1": 404, "/api/consoles/x": 400, "/api/consoles/70000": 400} {
		if r := f.Do("DELETE", route, nil, nil); r.Status != want {
			t.Fatalf("%s: %d", route, r.Status)
		}
	}
	if r := f.Do("DELETE", fmt.Sprintf("/api/consoles/%d", opened.EmbedPort), nil, nil); r.Status != 200 {
		t.Fatalf("close %d", r.Status)
	}
	if r := f.Post(fmt.Sprintf("/api/consoles/%d/credentials", opened.EmbedPort), nil); r.Status != 404 {
		t.Fatalf("the login of a closed console: %d", r.Status)
	}
	if !spawner.child(0).wasKilled() || len(f.Get("/api/forwards").Value["items"].([]any)) != 0 {
		t.Fatal("the tunnel is still there")
	}
	if _, err := http.Get(opened.URL); err == nil {
		t.Fatal("the console still answers")
	}
	// Closed while its tunnel starts again: that one goes too.
	opened = consoleOpened(t, f, spawner, consoleUpstream(t))
	s := stateOf(f.B)
	s.consolePause = func(int) time.Duration { return 0 }
	spawner.child(1).exit(1)
	fwdWaitFor(t, "the restart", func() bool { return spawner.count() == 3 })
	if r := f.Do("DELETE", fmt.Sprintf("/api/consoles/%d", opened.EmbedPort), nil, nil); r.Status != 200 {
		t.Fatalf("close during a restart %d", r.Status)
	}
	spawner.child(2).up(consoleUpstream(t))
	fwdWaitFor(t, "the tunnel nobody needs to go", func() bool {
		return spawner.child(2).wasKilled() && len(f.Get("/api/forwards").Value["items"].([]any)) == 0
	})
}

// stallingUpstream is a console behind a tunnel that can go bad: hang takes a request and answers
// nothing, cut ends it without an answer, as kubectl does after 30 seconds while it goes on running.
func stallingUpstream(t *testing.T) (port int, mode *atomic.Value) {
	t.Helper()
	mode = &atomic.Value{}
	mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case "hang":
			<-r.Context().Done()
		case "cut":
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		default:
			_, _ = w.Write([]byte("bad tunnel, while it was good"))
		}
	}))
	t.Cleanup(srv.Close)
	return embedPortOf(t, srv.URL), mode
}

func quickQuestions(s *fwdState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proxy := s.consoles[len(s.consoles)-1].embed
	proxy.opts.slow, proxy.opts.probeTimeout = 100*time.Millisecond, 100*time.Millisecond
}

// A tunnel that goes bad takes requests and answers none, or cuts them off, while its kubectl runs on.
// The console is asked for anything at all, and when that gets no answer either the tunnel is
// replaced and the request answered through the new one.
func TestAConsoleReplacesATunnelThatHangsOrCutsRequestsOff(t *testing.T) {
	for _, how := range []string{"hang", "cut"} {
		f, spawner := fwdFixture(t, nil)
		s := stateOf(f.B)
		s.consolePause = func(int) time.Duration { return 0 }
		bad, mode := stallingUpstream(t)
		good := consoleUpstream(t)
		opened := consoleOpened(t, f, spawner, bad)
		quickQuestions(s)
		mode.Store(how)

		answers := make(chan string, 2)
		for range 2 {
			go func() { _, body := embedTestGet(t, opened.Origin+"/api/overview", nil); answers <- body }()
		}
		fwdWaitFor(t, how+": another kubectl", func() bool { return spawner.count() == 2 })
		if !spawner.child(0).wasKilled() {
			t.Fatalf("%s: the bad kubectl still runs", how)
		}
		spawner.child(1).up(good)
		for range 2 {
			if body := <-answers; body != "GET /api/overview" {
				t.Fatalf("%s: answered %q", how, body)
			}
		}
		if spawner.count() != 2 {
			t.Fatalf("%s: %d kubectl runs", how, spawner.count())
		}
	}

	// The user's own forward is not Rubban's to replace: the console gets one beside it.
	g, spawner := fwdFixture(t, nil)
	id := g.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "mq", "resource": "services", "name": "orders", "localPort": 0, "remotePort": 15672}).Value["id"].(string)
	bad, mode := stallingUpstream(t)
	spawner.child(0).up(bad)
	mine := <-consoleOpen(g, context.Background(), consoleTestSpec)
	quickQuestions(stateOf(g.B))
	mode.Store("hang")
	answers := make(chan string, 1)
	go func() { _, body := embedTestGet(t, mine.Origin+"/api/overview", nil); answers <- body }()
	fwdWaitFor(t, "the console's own kubectl", func() bool { return spawner.count() == 2 })
	spawner.child(1).up(consoleUpstream(t))
	if body := <-answers; body != "GET /api/overview" || spawner.child(0).wasKilled() || fwdItem(t, g, id)["status"] != "ready" {
		t.Fatalf("answered %q, the user's kubectl killed: %v", body, spawner.child(0).wasKilled())
	}
}

// A request that only takes long, on a tunnel that answers others, is left to finish.
func TestASlowRequestOnAGoodTunnelIsLeftToFinish(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			time.Sleep(500 * time.Millisecond)
		}
		_, _ = w.Write([]byte("at last"))
	}))
	t.Cleanup(srv.Close)
	opened := consoleOpened(t, f, spawner, embedPortOf(t, srv.URL))
	quickQuestions(stateOf(f.B))
	if _, body := embedTestGet(t, opened.Origin+"/api/queues", nil); body != "at last" || spawner.count() != 1 {
		t.Fatalf("answered %q after %d kubectl runs", body, spawner.count())
	}
}

// "Forwarding from" says that kubectl listens, not that the pod can be reached: the first tunnel that
// brings an answer is the console's, and the silent ones go.
func TestAConsoleOpensOnATunnelThatAnswers(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := stateOf(f.B)
	s.tunnelAnswer = 50 * time.Millisecond
	bad, mode := stallingUpstream(t)
	mode.Store("hang")
	opening := consoleOpen(f, context.Background(), consoleTestSpec)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() == 1 })
	spawner.child(0).up(bad)
	fwdWaitFor(t, "a rival", func() bool { return spawner.count() == 2 })
	spawner.child(1).up(consoleUpstream(t))
	opened := <-opening
	if opened.err != nil {
		t.Fatal(opened.err)
	}
	if _, body := embedTestGet(t, opened.Origin+"/api/overview", nil); body != "GET /api/overview" {
		t.Fatalf("answered %q", body)
	}
	fwdWaitFor(t, "the silent tunnel to go", func() bool {
		return spawner.child(0).wasKilled() && len(f.Get("/api/forwards").Value["items"].([]any)) == 1
	})
	if spawner.child(1).wasKilled() {
		t.Fatal("the good tunnel went too")
	}
}

// A console that is only starting answers on no tunnel: it opens all the same, on one of them, and its
// page says what it waits for.
func TestAConsoleOpensWhenNoTunnelAnswersYet(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	stateOf(f.B).tunnelAnswer = 20 * time.Millisecond
	bad, mode := stallingUpstream(t)
	mode.Store("cut")
	opening := consoleOpen(f, context.Background(), consoleTestSpec)
	for i := range tunnelRivals {
		fwdWaitFor(t, "another try", func() bool { return spawner.count() == i+1 })
		spawner.child(i).up(bad)
	}
	if opened := <-opening; opened.err != nil {
		t.Fatal(opened.err)
	}
	fwdWaitFor(t, "one tunnel to be left", func() bool { return len(f.Get("/api/forwards").Value["items"].([]any)) == 1 })
}

func TestAConsoleThatCannotStartSaysWhyAndLeavesNothingBehind(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	opening := consoleOpen(f, context.Background(), consoleTestSpec)
	fwdWaitFor(t, "a kubectl", func() bool { return spawner.count() == 1 })
	spawner.child(0).say("error: pods \"orders-0\" not found\n")
	spawner.child(0).exit(1)
	r := <-opening
	if apierr.StatusOf(r.err) != 502 || !strings.Contains(r.err.Error(), `did not start: error: pods "orders-0" not found`) {
		t.Fatalf("%v", r.err)
	}
	if items := f.Get("/api/forwards").Value["items"].([]any); len(items) != 0 {
		t.Fatalf("left behind: %v", items)
	}
}

// consoleRestarted is Rubban started again on the data folder of f, with "dev" where url says.
func consoleRestarted(t *testing.T, f *servertest.Fixture, url *atomic.Value) (*servertest.Fixture, *fwdFakeSpawner) {
	t.Helper()
	_ = f.B.Close()
	g, spawner := fwdFixture(t, fwdContexts(url))
	if data, err := os.ReadFile(filepath.Join(f.B.DataDir(), "consoles.json")); err == nil {
		_ = os.MkdirAll(g.B.DataDir(), 0o700)
		if err := os.WriteFile(filepath.Join(g.B.DataDir(), "consoles.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return g, spawner
}

// The browser keeps a console's login and settings under its address, so the console has the same
// port again after a restart of Rubban, and no other console ever gets it.
func TestAConsoleHasItsPortAgainAfterARestart(t *testing.T) {
	var url atomic.Value
	url.Store("https://a")
	f, spawner := fwdFixture(t, fwdContexts(&url))
	first := consoleOpened(t, f, spawner, 41000)
	file := filepath.Join(f.B.DataDir(), "consoles.json")
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "dev") || strings.Contains(string(raw), "orders") {
		t.Fatalf("%v %s", err, raw)
	}
	if info, _ := os.Stat(file); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}

	f, spawner = consoleRestarted(t, f, &url)
	if again := consoleOpened(t, f, spawner, 41001); again.EmbedPort != first.EmbedPort || again.URL != first.URL {
		t.Fatalf("after the restart %s, before %s", again.URL, first.URL)
	}

	// The same names on another cluster are another console.
	url.Store("https://b")
	f, spawner = consoleRestarted(t, f, &url)
	other := consoleOpened(t, f, spawner, 41002)
	if other.EmbedPort == first.EmbedPort {
		t.Fatal("a console of another cluster got the first one's address")
	}

	// Another program took the port meanwhile: the console gets a new one and stays there.
	url.Store("https://a")
	f, spawner = consoleRestarted(t, f, &url)
	taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", first.EmbedPort))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	moved := consoleOpened(t, f, spawner, 41003)
	if moved.EmbedPort == first.EmbedPort || moved.EmbedPort == other.EmbedPort {
		t.Fatalf("moved to %d", moved.EmbedPort)
	}
	f, spawner = consoleRestarted(t, f, &url)
	if again := consoleOpened(t, f, spawner, 41004); again.EmbedPort != moved.EmbedPort {
		t.Fatalf("after the move and a restart %d, want %d", again.EmbedPort, moved.EmbedPort)
	}
}

func TestTheConsolesFileKeepsTheNewestAndSurvivesNonsense(t *testing.T) {
	var url atomic.Value
	url.Store("https://a")
	f, spawner := fwdFixture(t, fwdContexts(&url))
	s := stateOf(f.B)
	_ = os.MkdirAll(f.B.DataDir(), 0o700)
	write := func(data string) {
		if err := os.WriteFile(s.consolesPath(), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"half`)
	opened := consoleOpened(t, f, spawner, 41000)
	s.mu.Lock()
	c := s.consoles[0]
	s.mu.Unlock()
	for _, broken := range []string{"", "null", "[]", `{"half`} {
		write(broken)
		s.rememberConsole(c)
		if saved := s.savedConsoles(); len(saved) != 1 {
			t.Fatalf("after a file with %q: %v", broken, saved)
		}
	}
	saved := s.savedConsoles()
	for i := range consolesKept + 5 {
		saved[fmt.Sprintf("%032d", i)] = savedConsole{Port: 20000 + i, Used: time.Now().Add(-time.Duration(i+1) * time.Hour)}
	}
	data, _ := json.Marshal(saved)
	write(string(data))
	s.rememberConsole(c)
	saved = s.savedConsoles()
	_, newest := saved[fmt.Sprintf("%032d", 0)]
	_, oldest := saved[fmt.Sprintf("%032d", consolesKept+4)]
	if len(saved) != consolesKept || !newest || oldest || saved[consoleDigest(c.server, c.spec.Spec)].Port != opened.EmbedPort {
		t.Fatalf("%d entries, newest %v, oldest %v", len(saved), newest, oldest)
	}
}
