package live

// How a watch comes back: after the context behind it moved, a dropped connection, a refused token.

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/live/livetest"
)

func configMapsWatch(h *harness) *ResourceWatch {
	return newResourceWatch(context.Background(), "k", "ctx", Resource{Name: "configmaps", Version: "v1", Namespaced: true, Kind: "ConfigMap"}, "default", nil, h.live.pool, h.live.tx, h.live.tm, nil)
}

// An event of the old stream may be decoded just as forget (or resync) runs. It must not bring the old
// cluster's version back: the next cycle would watch the new cluster from there instead of listing,
// and the old cluster's objects would stay on screen as live.
func TestAnEventOfTheOldStreamDoesNotCancelTheNewList(t *testing.T) {
	h := newHarness(t, nil)
	for name, ask := range map[string]func(*ResourceWatch){"forget": (*ResourceWatch).forget, "resync": (*ResourceWatch).resync} {
		for _, typ := range []string{"MODIFIED", "BOOKMARK"} {
			w := configMapsWatch(h)
			w.synced, w.resourceVersion = true, "5000000"
			ask(w)
			err := w.handleEvent(Object{"type": typ, "object": Object{"kind": "ConfigMap", "metadata": Object{"uid": "u", "name": "old", "resourceVersion": "5000001"}}})
			if e, _ := asError(err); e == nil || !e.Canceled {
				t.Errorf("%s, then %s: the old stream must end, got %v", name, typ, err)
			}
			if w.resourceVersion != "" || w.pendingUpserts.len() != 0 {
				t.Errorf("%s, then %s: version %q, %d changes to send", name, typ, w.resourceVersion, w.pendingUpserts.len())
			}
		}
	}
}

// forget that comes between a cycle's lease and its first request finds nothing to cancel. The proxy
// of that lease still leads to the old cluster, so what it would list or watch does not count.
func TestForgetBetweenTheLeaseAndTheRequestListsAgain(t *testing.T) {
	h := newHarness(t, nil)
	h.api.Put("ADDED", configMap("old"))
	lease, err := h.live.pool.Acquire(context.Background(), "ctx")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	w := configMapsWatch(h)
	before := w.epoch
	w.forget()
	if err := w.list(lease, before); err == nil || w.synced || w.resourceVersion != "" {
		t.Fatalf("a list through the old proxy was kept: %v, synced %v, version %q", err, w.synced, w.resourceVersion)
	}
	w.resyncRequested, w.resourceVersion = false, "7"
	w.forget()
	done := make(chan error, 1)
	go func() { done <- w.watch(lease) }()
	select {
	case err := <-done:
		if e, _ := asError(err); e == nil || !e.Canceled {
			t.Fatalf("the watch ended with %v", err)
		}
	case <-time.After(2 * time.Second):
		w.stop()
		t.Fatal("a watch was opened through the old proxy")
	}
}

// forget that comes as the watch starts to wait for its next try must cut that wait short too.
func TestForgetAsTheRetryPauseBeginsIsNotLost(t *testing.T) {
	h := newHarness(t, nil)
	w := configMapsWatch(h)
	w.forget()
	t0 := time.Now()
	w.backOff(5 * time.Second)
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("slept %v although the context had moved", d)
	}
}

// cutFront stands between the live layer and the fake API server like kubectl proxy with a tunnel
// behind it: cut ends its open answers half way, and it goes on working.
type cutFront struct {
	*httptest.Server
	cutPath string // every answer for this path breaks off
}

func newCutFront(t *testing.T, api *livetest.Server, cutPath string) *cutFront {
	target, err := url.Parse(api.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1
	rp.ErrorLog = log.New(io.Discard, "", 0)
	f := &cutFront{cutPath: cutPath}
	f.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == f.cutPath {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, `{"node":`)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		rp.ServeHTTP(w, r)
	}))
	f.Config.ErrorLog = rp.ErrorLog
	f.Start()
	t.Cleanup(func() { f.CloseClientConnections(); f.Close() })
	return f
}

// An answer that breaks off half way (a kubelet behind the API server, a connection that is cut) says
// nothing about kubectl proxy: stopping it would cut every other view of the cluster too.
func TestAnAnswerThatBreaksOffLeavesTheProxyRunning(t *testing.T) {
	const summary = "/api/v1/nodes/n1/proxy/stats/summary"
	var front *cutFront
	h := newHarness(t, func(c *Config) {
		inner := c.Starter
		c.Starter = StarterFunc(func(ctx context.Context, kubeContext string) (Proxy, error) {
			p, err := inner.Start(ctx, kubeContext)
			p.(*fakeProxy).url = front.URL
			return p, err
		})
	})
	front = newCutFront(t, h.api, summary)
	h.api.Put("ADDED", configMap("a"))
	rec, unsub := h.watch("configmaps", "default", WatchOptions{})
	defer unsub()
	_, pos := rec.next(t, 0, isState("live"))
	waitFor(t, "watch open", func() bool { return h.api.Watchers() == 1 })
	_, err := h.live.Raw(context.Background(), "fake", summary, RawOptions{})
	if e, _ := asError(err); e == nil || e.Status != 502 || !strings.Contains(e.Message, "interrupted") {
		t.Fatalf("a cut answer is an error of that request, got %v", err)
	}
	// The watch's own stream cut: it comes back at once, through the same proxy.
	front.CloseClientConnections()
	st, pos := rec.next(t, pos, isState("reconnecting"))
	if !strings.Contains(st.status.Message, "Retrying in 1s.") {
		t.Fatalf("status %+v", st.status)
	}
	rec.next(t, pos, isState("live"))
	if n := h.starts.Load(); n != 1 || h.proxies[0].isStopped() {
		t.Fatalf("%d proxies started, the first one stopped: %v", n, h.proxies[0].isStopped())
	}
}

// A watch that came back and stayed open for a while has recovered: the next cut is a first failure
// again, retried at once and without reading the whole list, not one more in a growing row. A
// connection that is cut as soon as it is back has not recovered, and the delay grows.
func TestAReconnectThatHeldStartsTheRetryDelaysOver(t *testing.T) {
	for _, c := range []struct {
		settled  time.Duration
		attempts []int
	}{{50 * time.Millisecond, []int{1, 1, 1, 1}}, {time.Hour, []int{1, 2}}} {
		h := newHarness(t, nil)
		h.live.tm.Settled = c.settled
		front := newCutFront(t, h.api, "")
		h.live.pool.starter = StarterFunc(func(context.Context, string) (Proxy, error) { return newFakeProxy(front.URL), nil })
		h.api.Put("ADDED", configMap("a"))
		rec, unsub := h.watch("configmaps", "default", WatchOptions{})
		defer unsub()
		_, pos := rec.next(t, 0, isState("live"))
		for cut, want := range c.attempts {
			waitFor(t, "watch open", func() bool { return h.api.Watchers() == 1 })
			time.Sleep(100 * time.Millisecond)
			front.CloseClientConnections()
			var st event
			st, pos = rec.next(t, pos, isState("reconnecting"))
			if st.status.Attempt != want {
				t.Fatalf("settled after %v: cut %d is attempt %d, want %d (%s)", c.settled, cut+1, st.status.Attempt, want, st.status.Message)
			}
			_, pos = rec.next(t, pos, isState("live"))
		}
		if n := h.api.Count(func(r string) bool { return strings.Contains(r, "configmaps?limit=") }); n != 1 {
			t.Fatalf("the whole list was read %d times", n)
		}
	}
}

// An API server that is shutting down, or a gateway that does not hold streams, answers a watch with
// 200 and ends it at once. That is a failure like any other: a pause that grows, and a status that
// says so, not thousands of watches a second behind a "live" badge.
func TestAWatchThatEndsAtOnceBacksOff(t *testing.T) {
	var watches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") == "1" {
			watches.Add(1)
			return
		}
		_, _ = io.WriteString(w, `{"kind":"ConfigMapList","apiVersion":"v1","metadata":{"resourceVersion":"5"},"items":[]}`)
	}))
	defer srv.Close()
	h := newHarness(t, func(c *Config) {
		c.Starter = StarterFunc(func(context.Context, string) (Proxy, error) { return newFakeProxy(srv.URL), nil })
	})
	w := configMapsWatch(h)
	defer w.stop()
	rec := &recorder{}
	if _, ok := w.subscribe(rec); !ok {
		t.Fatal("not subscribed")
	}
	_, pos := rec.next(t, 0, isKind("reset"))
	st, pos := rec.next(t, pos, isState("reconnecting"))
	if !strings.Contains(st.status.Message, "ended the watch at once") {
		t.Fatalf("status %+v", st.status)
	}
	if st, _ = rec.next(t, pos, isState("reconnecting")); st.status.Attempt != 2 {
		t.Fatalf("the second one is attempt %d", st.status.Attempt)
	}
	if n := watches.Load(); n != 2 {
		t.Fatalf("%d watches for two attempts", n)
	}
}

// movedRecorder is told when the context behind its watch came to mean another cluster.
type movedRecorder struct{ pageRecorder }

func (r *movedRecorder) Moved() { r.add(event{kind: "moved"}) }

// From forget until the new cluster's list is complete, which can take long or never happen, nobody
// may hold or be given the old cluster's objects as the list of this context: kubectl's writes already
// go to the new cluster, where an object of the same name may exist.
func TestForgetTakesTheOldClustersObjectsAwayAtOnce(t *testing.T) {
	a, b := livetest.New(), livetest.New()
	defer a.Close()
	defer b.Close()
	a.Put("ADDED", configMap("app", "cluster", "a"))
	for _, name := range []string{"app", "app2", "app3"} {
		b.Put("ADDED", configMap(name, "cluster", "b"))
	}
	b.SetPageSize(1)
	release := b.HoldPages(true)
	h := newHarness(t, nil)
	var target atomic.Value
	target.Store(a.BaseURL())
	h.live.pool.starter = StarterFunc(func(context.Context, string) (Proxy, error) { return newFakeProxy(target.Load().(string)), nil })
	plain, unsub := h.watch("configmaps", "default", WatchOptions{})
	defer unsub()
	open := &movedRecorder{}
	unsubOpen, err := h.live.Watch(context.Background(), "fake", "configmaps", "default", open, WatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer unsubOpen()
	_, plainPos := plain.next(t, 0, isState("live"))
	_, pos := open.next(t, 0, isState("live"))
	waitFor(t, "watch open on a", func() bool { return a.Watchers() == 1 })

	target.Store(b.BaseURL())
	h.live.Forget("fake")
	st, _ := open.next(t, pos, isKind("status"))
	if st.status.State != "connecting" || !strings.Contains(st.status.Message, "kubeconfig") {
		t.Fatalf("status after the move %+v", st.status)
	}
	_, pos = open.next(t, pos, isKind("moved"))
	if reset, _ := plain.next(t, plainPos, isKind("reset")); len(reset.items) != 0 {
		t.Fatalf("a listener that cannot be told keeps %v", names(reset.items))
	}
	page, pos := open.next(t, pos, isKind("page")) // the new list is on its way, one page of three
	if got := objOf(page.items[0]["data"])["cluster"]; got != "b" {
		t.Fatalf("a page of cluster %v", got)
	}
	late, unsubLate := h.watch("configmaps", "default", WatchOptions{})
	defer unsubLate()
	if _, ok := late.find(func(e event) bool { return e.kind == "reset" || e.status.State == "live" }); ok {
		t.Fatalf("a view opened before the new list was complete got %+v", late.snapshot())
	}
	release <- struct{}{}
	release <- struct{}{}
	if synced, _ := open.next(t, pos, isKind("synced")); len(synced.items) != 3 {
		t.Fatalf("%d objects of the new cluster", len(synced.items))
	}
	reset, _ := late.next(t, 0, isKind("reset"))
	if len(reset.items) != 3 {
		t.Fatalf("the late view got %v", names(reset.items))
	}
}

// A page of a list that began before forget is the old cluster's.
func TestPagesOfAListFromBeforeForgetAreNotShown(t *testing.T) {
	h := newHarness(t, nil)
	w := configMapsWatch(h)
	rec := &pageRecorder{}
	w.running = true // no loop: the test plays it
	if _, ok := w.subscribe(rec); !ok {
		t.Fatal("not subscribed")
	}
	w.listGen = 1
	w.streamPage(1, 0, []Object{{"metadata": Object{"name": "one"}}}, 1, true)
	w.forget()
	w.streamPage(1, 0, []Object{{"metadata": Object{"name": "two"}}}, 0, false)
	if n := rec.count("page"); n != 1 {
		t.Fatalf("%d pages shown, one of them after the context moved", n)
	}
}

// kubectl proxy answers with the 401 of the API server and gets a new token for the next request: a
// token refused once must not end a view. Refused twice in a row, the user has to sign in.
func TestAViewOutlivesATokenRefusedOnce(t *testing.T) {
	for refusals, survives := range map[int]bool{1: true, 2: false} {
		h := newHarness(t, nil)
		h.api.Put("ADDED", configMap("a"))
		rec, unsub := h.watch("configmaps", "default", WatchOptions{})
		defer unsub()
		_, pos := rec.next(t, 0, isState("live"))
		waitFor(t, "watch open", func() bool { return h.api.Watchers() == 1 })
		h.api.SetFail("configmaps", 401, refusals)
		h.api.DropWatches()
		if !survives {
			fatal, _ := rec.next(t, pos, isKind("fatal"))
			if e, _ := asError(fatal.err); e == nil || e.Status != 401 {
				t.Fatalf("fatal %v", fatal.err)
			}
			continue
		}
		_, pos = rec.next(t, pos, isState("reconnecting"))
		_, pos = rec.next(t, pos, isState("live"))
		h.api.Put("ADDED", configMap("later"))
		rec.next(t, pos, isKind("changes"))
	}
}

// A watch refused with 403 is polled, and tried again now and then: the permission may have been
// missing for a moment only. The list goes on as it was while the answer stays 403.
func TestAPolledListTriesTheWatchAgain(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.PollInterval = 20 * time.Millisecond })
	h.live.tm.WatchRetry = 100 * time.Millisecond
	h.api.ForbidWatch("configmaps", true)
	h.api.Put("ADDED", configMap("a"))
	rec, unsub := h.watch("configmaps", "default", WatchOptions{})
	defer unsub()
	_, pos := rec.next(t, 0, isState("polling"))
	watches := func() int {
		return h.api.Count(func(r string) bool { return strings.Contains(r, "configmaps?watch=1") })
	}
	waitFor(t, "a second try", func() bool { return watches() >= 3 })
	for _, e := range rec.snapshot()[pos:] {
		if e.kind == "status" || e.kind == "fatal" {
			t.Fatalf("a refused try shows: %+v", e)
		}
	}
	h.api.ForbidWatch("configmaps", false)
	rec.next(t, pos, isState("live"))
	waitFor(t, "watch open", func() bool { return h.api.Watchers() == 1 })
}

// While a sign-in has expired every request runs the credential plugin once more, so one watch of the
// context goes on trying and the others wait. As soon as a request works, whoever made it, all go on.
func TestOneWatchTriesWhileAContextIsSignedOut(t *testing.T) {
	const failure = "getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1"
	var expired atomic.Bool
	var refused atomic.Int32
	var front *httptest.Server
	h := newHarness(t, func(c *Config) {
		c.SignedOut = func(message string) bool { return strings.Contains(message, "getting credentials") }
		c.Starter = StarterFunc(func(context.Context, string) (Proxy, error) { return newFakeProxy(front.URL), nil })
	})
	h.live.tm.SignInProbe = 300 * time.Millisecond
	pass := newCutFront(t, h.api, "").Config.Handler
	front = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expired.Load() {
			refused.Add(1)
			http.Error(w, failure, 500)
			return
		}
		pass.ServeHTTP(w, r)
	}))
	defer func() { front.CloseClientConnections(); front.Close() }()
	kinds := []string{"configmaps", "secrets", "pods", "events", "namespaces", "deployments"}
	var recs []*recorder
	for _, kind := range kinds {
		rec, unsub := h.watch(kind, "*", WatchOptions{})
		defer unsub()
		rec.next(t, 0, isState("live"))
		recs = append(recs, rec)
	}
	signOut := func() (from []int) {
		waitFor(t, "every watch open", func() bool { return h.api.Watchers() == len(kinds) })
		for _, rec := range recs {
			from = append(from, len(rec.snapshot()))
		}
		expired.Store(true)
		h.api.DropWatches()
		for i, rec := range recs {
			st, _ := rec.next(t, from[i], isState("reconnecting"))
			if !strings.Contains(st.status.Message, "Waiting for you to sign in") {
				t.Fatalf("%s: %s", kinds[i], st.status.Message)
			}
		}
		return from
	}
	live := func(what string, from []int) {
		t.Helper()
		t0 := time.Now()
		for i, rec := range recs {
			_, _ = rec.next(t, from[i], isState("live"))
		}
		if d := time.Since(t0); d > time.Second {
			t.Fatalf("%s: live after %v", what, d)
		}
	}

	from := signOut()
	before := refused.Load()
	time.Sleep(1200 * time.Millisecond)
	if n := refused.Load() - before; n < 2 || n > 7 {
		t.Fatalf("%d requests of %d watches in 1.2 s, with a try every 0.3 s", n, len(kinds))
	}
	expired.Store(false)
	live("the try that worked", from)

	h.live.tm.SignInProbe = time.Hour // read by new watches only: these have theirs
	for _, w := range h.live.watchesOf("fake") {
		w.mu.Lock()
		w.tm.SignInProbe = time.Hour
		w.mu.Unlock()
	}
	from = signOut()
	expired.Store(false)
	h.live.Invalidate("fake") // the user signed in and pressed Retry
	live("Invalidate", from)

	from = signOut()
	expired.Store(false)
	if _, err := h.live.Raw(context.Background(), "fake", "/version", RawOptions{}); err != nil {
		t.Fatal(err)
	}
	live("another request that worked", from)
}

// The watch that tries for the others may be closed with its page: another one takes over.
func TestTheWaitForASignInOutlivesTheWatchThatTries(t *testing.T) {
	var s signIns
	a, b := &ResourceWatch{context: "c"}, &ResourceWatch{context: "c"}
	if !s.probes(a) || s.probes(b) || !s.probes(a) {
		t.Fatal("one watch tries")
	}
	s.leave(b)
	if s.probes(b) {
		t.Fatal("only the one that tries can hand over")
	}
	s.leave(a)
	if !s.probes(b) || s.probes(a) {
		t.Fatal("the next one takes over")
	}
	if !s.done("c") || s.done("c") {
		t.Fatal("done ends the wait once")
	}
}

// 500 large objects (Helm release Secrets, dashboards in ConfigMaps) can be more than one answer may
// hold. The page is asked for again with fewer objects, and the list keeps that size to its end.
func TestAPageLargerThanAnAnswerMayBeIsReadInSmallerOnes(t *testing.T) {
	h := newHarness(t, nil)
	h.live.tx.limit = 20_000
	h.api.SetPageSize(500)
	for _, name := range strings.Split("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN", "") {
		h.api.Put("ADDED", configMap(name, "blob", strings.Repeat("x", 1000))) // 40 KB together
	}
	pages := func() (sizes []string) {
		for _, r := range h.api.Requests() {
			if _, query, ok := strings.Cut(r, "configmaps?limit="); ok {
				size, _, _ := strings.Cut(query, "&")
				sizes = append(sizes, size)
			}
		}
		return sizes
	}
	list, err := h.live.List(context.Background(), "fake", "configmaps", "default", ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(listOf(list["items"])); n != 40 {
		t.Fatalf("%d of 40 objects", n)
	}
	if got := strings.Join(pages(), " "); got != "500 125 31 7 7 7 7 7 7" {
		t.Fatalf("pages asked for: %s", got)
	}
	rec, unsub := h.watch("configmaps", "default", WatchOptions{})
	defer unsub()
	reset, _ := rec.next(t, 0, isKind("reset"))
	if len(reset.items) != 40 || rec.count("status") > 2 {
		t.Fatalf("%d objects, events %+v", len(reset.items), rec.count("status"))
	}
	// One object that is too large by itself stays an error.
	h.live.tx.limit = 500
	if _, err := h.live.List(context.Background(), "fake", "configmaps", "default", ListOptions{}); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("an object above the limit: %v", err)
	}
}
