package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
	"github.com/coder/websocket"
)

// logBackend is a backend whose pod lists come from the test and whose log readers are fakes.
type logBackend struct {
	t       *testing.T
	b       *server.Backend
	conn    server.Connection
	spawner *fwdFakeSpawner
	hooks   *testHooks

	mu   sync.Mutex
	pods []map[string]any
	fail string
}

func pod(name, phase string, containers ...string) map[string]any {
	var cs []any
	for _, c := range containers {
		cs = append(cs, map[string]any{"name": c})
	}
	return map[string]any{"metadata": map[string]any{"name": name, "namespace": "apps"}, "spec": map[string]any{"containers": cs}, "status": map[string]any{"phase": phase}}
}

func newLogBackend(t *testing.T, pods ...map[string]any) *logBackend {
	t.Helper()
	lb := &logBackend{t: t, pods: pods, spawner: &fwdFakeSpawner{}}
	runner := func(_ context.Context, _ string, args []string, _ server.RunOptions) (server.Result, error) {
		lb.mu.Lock()
		defer lb.mu.Unlock()
		if lb.fail != "" {
			return server.Result{Stderr: lb.fail, Code: 1}, nil
		}
		items := make([]any, len(lb.pods))
		for i, p := range lb.pods {
			items[i] = p
		}
		return servertest.Out(map[string]any{"items": items}, 0), nil
	}
	lb.b = server.New(server.Options{DataDir: filepath.Join(t.TempDir(), "data"), KubectlPath: "test-kubectl", Runner: runner})
	lb.hooks = &testHooks{spawn: lb.spawner.spawn, poll: 25 * time.Millisecond, restartDelay: func(int) time.Duration { return 5 * time.Millisecond }}
	hooksByBackend.Store(lb.b, lb.hooks)
	t.Cleanup(func() { hooksByBackend.Delete(lb.b) })
	conn, err := lb.b.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	lb.conn = conn
	t.Cleanup(func() { lb.b.Close() })
	return lb
}

func (lb *logBackend) setPods(pods ...map[string]any) { lb.mu.Lock(); lb.pods = pods; lb.mu.Unlock() }

// setFail makes the pod list fail with a message, or work again.
func (lb *logBackend) setFail(message string) { lb.mu.Lock(); lb.fail = message; lb.mu.Unlock() }

type logClient struct {
	t       *testing.T
	ws      *websocket.Conn
	mu      sync.Mutex
	text    []string
	control []map[string]any
	closed  bool
	status  websocket.StatusCode
}

func (lb *logBackend) dial(q url.Values) *logClient {
	lb.t.Helper()
	q.Set("token", lb.conn.Token)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(lb.conn.URL, "http")+"/api/logs?"+q.Encode(), nil)
	if err != nil {
		lb.t.Fatal(err)
	}
	ws.SetReadLimit(-1) // a browser takes frames of any size
	lc := &logClient{t: lb.t, ws: ws}
	lb.t.Cleanup(func() { ws.CloseNow() })
	go func() {
		for {
			kind, data, err := ws.Read(context.Background())
			lc.mu.Lock()
			if err != nil {
				lc.closed, lc.status = true, websocket.CloseStatus(err)
				lc.mu.Unlock()
				return
			}
			if kind == websocket.MessageBinary {
				var m map[string]any
				if json.Unmarshal(data, &m) == nil {
					lc.control = append(lc.control, m)
				}
			} else {
				lc.text = append(lc.text, string(data))
			}
			lc.mu.Unlock()
		}
	}()
	return lc
}

func (lc *logClient) all() string {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return strings.Join(lc.text, "")
}
func (lc *logClient) controls(kind string) []map[string]any {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	var out []map[string]any
	for _, m := range lc.control {
		if m["type"] == kind {
			out = append(out, m)
		}
	}
	return out
}
func (lc *logClient) isClosed() (bool, websocket.StatusCode) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.closed, lc.status
}

func logQuery(extra ...string) url.Values {
	q := url.Values{"context": {"dev"}, "namespace": {"apps"}, "selector": {"app=web"}, "tail": {"50"}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return q
}

func TestMultiLogsStartAReaderPerPodAndPrefixEveryLine(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"), pod("web-2", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "two readers", func() bool { return lb.spawner.count() == 2 })
	args := map[string][]string{}
	for i := 0; i < 2; i++ {
		c := lb.spawner.child(i)
		args[c.args[3]] = c.args
	}
	want := []string{"--context=dev", "--namespace=apps", "logs", "web-1", "--container=app", "--follow=true", "--tail=50", "--timestamps=true"}
	if !reflect.DeepEqual(args["web-1"], want) || args["web-2"][3] != "web-2" || lb.spawner.command != "test-kubectl" {
		t.Fatalf("args %v", args)
	}
	for i := 0; i < 2; i++ {
		c := lb.spawner.child(i)
		name := c.args[3]
		c.say("hello from " + name + "\npartial ")
		c.say("line\r\nnext")
	}
	fwdWaitFor(t, "prefixed lines", func() bool {
		return strings.Contains(lc.all(), "[web-1/app] hello from web-1\n") && strings.Contains(lc.all(), "[web-2/app] partial line\n")
	})
	if strings.Contains(lc.all(), "next") {
		t.Fatalf("an unfinished line waits for its newline: %q", lc.all())
	}
	lb.spawner.child(0).exit(0)
	fwdWaitFor(t, "flush on exit", func() bool {
		return strings.Contains(lc.all(), "[web-1/app] next\n") || strings.Contains(lc.all(), "[web-2/app] next\n")
	})
}

func TestMultiLogsSendBinaryControlFramesForPodsAndReaders(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app", "sidecar"), pod("web-2", "Pending", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "pods frame", func() bool { return len(lc.controls("pods")) >= 1 })
	frame := lc.controls("pods")[0]
	want := []any{
		map[string]any{"pod": "web-1", "containers": []any{"app", "sidecar"}, "phase": "Running"},
		map[string]any{"pod": "web-2", "containers": []any{"app"}, "phase": "Pending"},
	}
	if !reflect.DeepEqual(frame["items"], want) {
		t.Fatalf("items %v", frame["items"])
	}
	// One reader per container of running pods; the pending pod has no log yet.
	fwdWaitFor(t, "two readers", func() bool { return lb.spawner.count() == 2 })
	fwdWaitFor(t, "reader frames", func() bool { return len(lc.controls("reader")) == 2 })
	for _, m := range lc.controls("reader") {
		if m["state"] != "started" || m["pod"] != "web-1" {
			t.Fatalf("%v", m)
		}
	}
	// Control frames are not log text.
	if strings.Contains(lc.all(), `"type"`) {
		t.Fatalf("control leaked into the log: %q", lc.all())
	}
	lb.spawner.child(0).exit(0)
	fwdWaitFor(t, "ended frame", func() bool {
		for _, m := range lc.controls("reader") {
			if m["state"] == "ended" {
				return m["code"] == float64(0)
			}
		}
		return false
	})
	// The pending pod starts running: a new pods frame and a reader.
	lb.setPods(pod("web-1", "Running", "app", "sidecar"), pod("web-2", "Running", "app"))
	fwdWaitFor(t, "reader for the pod that started", func() bool { return lb.spawner.count() == 3 })
	fwdWaitFor(t, "second pods frame", func() bool { return len(lc.controls("pods")) >= 2 })
}

func TestMultiLogsPickUpNewPodsAndStopDeletedOnes(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "first reader", func() bool { return lb.spawner.count() == 1 })
	lb.setPods(pod("web-1", "Running", "app"), pod("web-3", "Running", "app"))
	fwdWaitFor(t, "reader for the new pod", func() bool { return lb.spawner.count() == 2 })
	if got := lb.spawner.child(1).args[3]; got != "web-3" {
		t.Fatalf("new reader for %s", got)
	}
	lb.spawner.child(1).say("scaled up\n")
	fwdWaitFor(t, "new pod's lines", func() bool { return strings.Contains(lc.all(), "[web-3/app] scaled up\n") })
	// web-1 is deleted: its reader is killed, web-3 keeps going.
	lb.setPods(pod("web-3", "Running", "app"))
	fwdWaitFor(t, "deleted pod's reader killed", func() bool { return lb.spawner.child(0).wasKilled() })
	if lb.spawner.child(1).wasKilled() {
		t.Fatal("the other reader must keep running")
	}
	// A deleted pod is not restarted by the exit its kill causes.
	time.Sleep(80 * time.Millisecond)
	if lb.spawner.count() != 2 {
		t.Fatalf("readers %d", lb.spawner.count())
	}
}

func TestMultiLogsRestartAReaderWhileThePodRunsAndRestAfterFive(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lb.dial(logQuery())
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() == 1 })
	lb.spawner.child(0).exit(0) // the container restarted: kubectl logs ended
	fwdWaitFor(t, "restart", func() bool { return lb.spawner.count() == 2 })
	// Nothing was sent yet, so the restarted reader asks for the same lines.
	if first, again := lb.spawner.child(0).args, lb.spawner.child(1).args; !reflect.DeepEqual(again, first) {
		t.Fatalf("restart args %v", again)
	}
	// Every restart ends at once without a line. Five restarts, then the reader rests.
	for i := 1; i < 6; i++ {
		i := i
		fwdWaitFor(t, "child", func() bool { return lb.spawner.count() > i })
		lb.spawner.child(i).exit(1)
	}
	time.Sleep(150 * time.Millisecond)
	if lb.spawner.count() != 6 {
		t.Fatalf("1 start + 5 restarts expected, got %d", lb.spawner.count())
	}
}

func TestMultiLogsRestartCountStartsOverOnceTheReaderProducesOutput(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lb.dial(logQuery())
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() == 1 })
	for i := 0; i < 8; i++ {
		i := i
		fwdWaitFor(t, "child", func() bool { return lb.spawner.count() > i })
		lb.spawner.child(i).say(fmt.Sprintf("2026-12-28T10:00:%02d.5Z alive\n", i))
		lb.spawner.child(i).exit(0)
	}
	fwdWaitFor(t, "still restarting after eight healthy runs", func() bool { return lb.spawner.count() >= 9 })
}

func TestMultiLogsDoNotRestartAReaderOfAPodThatStoppedRunning(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lb.hooks.restartDelay = func(int) time.Duration { return 120 * time.Millisecond }
	lb.dial(logQuery())
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() == 1 })
	lb.spawner.child(0).exit(0)
	lb.setPods(pod("web-1", "Failed", "app")) // the pod is gone by the time the delay is over
	time.Sleep(300 * time.Millisecond)
	if lb.spawner.count() != 1 {
		t.Fatalf("readers %d", lb.spawner.count())
	}
}

func TestMultiLogsHonourContainerFilterFlagsAndLimit(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app", "sidecar"), pod("web-2", "Running", "app", "sidecar"))
	lc := lb.dial(logQuery("container", "sidecar", "timestamps", "true", "since", "300", "maxRequests", "1"))
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() >= 1 })
	time.Sleep(60 * time.Millisecond)
	if lb.spawner.count() != 1 {
		t.Fatalf("maxRequests=1 allows one reader, got %d", lb.spawner.count())
	}
	args := lb.spawner.child(0).args
	for _, want := range []string{"--container=sidecar", "--timestamps=true", "--since=300s", "--tail=50"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %s in %v", want, args)
		}
	}
	fwdWaitFor(t, "limit notice", func() bool { return strings.Contains(lc.all(), "[rubban] Following the first 1 containers") })
}

func TestMultiLogsOverTheLimitLeaveOutSidecarsBeforePodsAndSaySo(t *testing.T) {
	// A pod that is gone comes after the running ones, whatever its name.
	lb := newLogBackend(t, pod("web-0", "Failed", "app"), pod("web-1", "Running", "app", "istio-proxy"), pod("web-2", "Running", "app", "istio-proxy"), pod("web-3", "Running", "app", "istio-proxy"))
	lc := lb.dial(logQuery("maxRequests", "4"))
	fwdWaitFor(t, "four readers", func() bool { return lb.spawner.count() == 4 })
	var got []string
	for i := 0; i < 4; i++ {
		got = append(got, lb.spawner.child(i).args[3]+"/"+strings.TrimPrefix(lb.spawner.child(i).args[4], "--container="))
	}
	if want := []string{"web-1/app", "web-2/app", "web-3/app", "web-1/istio-proxy"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("followed %v, want %v", got, want)
	}
	unread := func() string {
		frames := lc.controls("pods")
		if len(frames) == 0 {
			return ""
		}
		out := ""
		for _, item := range frames[len(frames)-1]["items"].([]any) {
			p := item.(map[string]any)
			if p["unread"] != nil {
				out += fmt.Sprint(p["pod"], p["unread"], " ")
			}
		}
		return out
	}
	fwdWaitFor(t, "the containers left out", func() bool { return unread() == "web-0[app] web-2[istio-proxy] web-3[istio-proxy] " })
	// A pod that goes makes room.
	lb.setPods(pod("web-2", "Running", "app", "istio-proxy"), pod("web-3", "Running", "app", "istio-proxy"))
	fwdWaitFor(t, "nothing left out", func() bool { return len(lc.controls("pods")) > 1 && unread() == "" })
	fwdWaitFor(t, "six readers", func() bool { return lb.spawner.count() == 6 })
}

func TestMultiLogsWithoutFollowEndWhenEveryReaderEnded(t *testing.T) {
	lb := newLogBackend(t, pod("job-1", "Succeeded", "main"), pod("job-2", "Failed", "main"))
	lc := lb.dial(logQuery("follow", "false", "previous", "false"))
	fwdWaitFor(t, "readers for finished pods too", func() bool { return lb.spawner.count() == 2 })
	if !slices.Contains(lb.spawner.child(0).args, "--follow=false") {
		t.Fatalf("%v", lb.spawner.child(0).args)
	}
	lb.spawner.child(0).say("done\n")
	lb.spawner.child(0).exit(0)
	lb.spawner.child(1).exit(0)
	fwdWaitFor(t, "session end", func() bool { closed, _ := lc.isClosed(); return closed })
	if _, status := lc.isClosed(); status != websocket.StatusNormalClosure || !strings.Contains(lc.all(), "[job-1/main] done\n") {
		t.Fatalf("status %d %q", status, lc.all())
	}
	if lb.spawner.count() != 2 {
		t.Fatal("no restarts without follow")
	}
}

func TestMultiLogsKillEveryReaderWhenTheSocketCloses(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"), pod("web-2", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "readers", func() bool { return lb.spawner.count() == 2 })
	lc.ws.Close(websocket.StatusNormalClosure, "bye")
	fwdWaitFor(t, "readers killed", func() bool { return lb.spawner.child(0).wasKilled() && lb.spawner.child(1).wasKilled() })
}

func TestMultiLogsRejectBadRequestsWithoutStartingKubectl(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	for name, q := range map[string]url.Values{
		"bad selector":   logQuery("selector", "app=web --all"),
		"no namespace":   {"context": {"dev"}, "selector": {"app=web"}},
		"bad namespace":  logQuery("namespace", "Bad NS"),
		"bad container":  logQuery("container", "-x;y"),
		"bad tail":       logQuery("tail", "lots"),
		"bad since":      logQuery("since", "0"),
		"bad since time": logQuery("sinceTime", "03:12"),
		"future time":    logQuery("sinceTime", time.Now().Add(time.Hour).Format(time.RFC3339)),
		"both since":     logQuery("since", "60", "sinceTime", "2026-12-01T03:12:00Z"),
		"bad previous":   logQuery("previous", "maybe"),
		"too many reads": logQuery("maxRequests", "51"),
		"no context":     {"namespace": {"apps"}, "selector": {"app=web"}},
	} {
		lc := lb.dial(q)
		fwdWaitFor(t, name+" closed", func() bool { closed, _ := lc.isClosed(); return closed })
		if _, status := lc.isClosed(); status != websocket.StatusPolicyViolation || !strings.Contains(lc.all(), "[error]") {
			t.Errorf("%s: status %d text %q", name, status, lc.all())
		}
	}
	if lb.spawner.count() != 0 {
		t.Fatal("nothing may start for an invalid request")
	}
}

func TestMultiLogsReportAFailedPodListAndMarkExpiredCredentials(t *testing.T) {
	lb := newLogBackend(t)
	lb.fail = "Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1"
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "closed", func() bool { closed, _ := lc.isClosed(); return closed })
	if _, status := lc.isClosed(); status != websocket.StatusInternalError || !strings.Contains(lc.all(), "[error]") {
		t.Fatalf("status %d %q", status, lc.all())
	}
	if lb.b.CredentialStatus("dev") != "expired" {
		t.Fatalf("auth %+v", lb.b.CredentialStatus("dev"))
	}
}

func TestLogsOfAWorkloadWithTwoHyphensInItsLabel(t *testing.T) {
	args, err := Args(map[string]string{"context": "dev", "namespace": "apps", "selector": "app=pr-42--checkout"})
	if err != nil || !slices.Contains(args, "--selector=app=pr-42--checkout") {
		t.Fatalf("%v %v", args, err)
	}
	if m, err := parseMultiLog(map[string]string{"context": "dev", "namespace": "apps", "selector": "app=pr-42--checkout"}); err != nil || m.selector != "app=pr-42--checkout" {
		t.Fatalf("%q %v", m.selector, err)
	}
}

func TestSinglePodLogsKeepTheirOwnPath(t *testing.T) {
	args, err := Args(map[string]string{"context": "dev", "namespace": "apps", "pod": "web-1", "container": "app", "tail": "10"})
	if err != nil || !reflect.DeepEqual(args, []string{"--context=dev", "--namespace=apps", "logs", "web-1", "--follow=true", "--tail=10", "--container=app"}) {
		t.Fatalf("%v %v", args, err)
	}
}

func TestAllContainersOfAPodAreMoreThanKubectlFollowsUnasked(t *testing.T) {
	// kubectl refuses to follow more than five streams unless told how many it may, and counts init
	// containers too: a CNI agent or a pod with a few init containers showed only that refusal.
	args, err := Args(map[string]string{"context": "dev", "namespace": "apps", "pod": "cilium-x", "container": "*", "tail": "10"})
	if want := []string{"--context=dev", "--namespace=apps", "logs", "cilium-x", "--follow=true", "--tail=10", "--all-containers=true", "--prefix=true", "--max-log-requests=100"}; err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("%v %v", args, err)
	}
}

func TestMultiLogsShowAnEndlessLineInPiecesInsteadOfHoldingItAll(t *testing.T) {
	// A container that never writes a newline (a progress bar, binary output) must not grow the
	// reader's buffer for as long as the dock is open: past maxPartialLine the text goes out as a line.
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() == 1 })
	chunk := strings.Repeat("x", 16*1024)
	for i := 0; i < 12; i++ {
		lb.spawner.child(0).say(chunk)
	}
	fwdWaitFor(t, "pieces of the endless line", func() bool { return strings.Count(lc.all(), "x") >= 2*maxPartialLine })
	for _, line := range strings.SplitAfter(lc.all(), "\n") {
		if line != "" && (!strings.HasPrefix(line, "[web-1/app] ") || len(line) > maxPartialLine+64) {
			t.Fatalf("piece %q... (%d bytes)", line[:min(len(line), 40)], len(line))
		}
	}
}

func TestMultiLogsCutAnEndlessLineOnlyBetweenCharacters(t *testing.T) {
	// The socket sends text frames, which a browser refuses (and closes the stream for) when they
	// are not valid UTF-8, so a piece of an endless line must not end inside a character.
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "reader", func() bool { return lb.spawner.count() == 1 })
	lb.spawner.child(0).say(strings.Repeat("x", maxPartialLine-1) + "é" + strings.Repeat("ربان", 20000))
	fwdWaitFor(t, "two pieces", func() bool { return strings.Count(lc.all(), "[web-1/app] ") >= 2 })
	lc.mu.Lock()
	frames := append([]string(nil), lc.text...)
	lc.mu.Unlock()
	for i, frame := range frames {
		if !utf8.ValidString(frame) {
			t.Fatalf("frame %d is not valid UTF-8", i)
		}
	}
	// Valid, and nothing lost: the character at the cut arrives whole, not as U+FFFD.
	if all := lc.all(); strings.Contains(all, "\uFFFD") || !strings.Contains(all, "xé") && !strings.Contains(all, "x\n[web-1/app] é") {
		t.Fatalf("the character at the cut was damaged: %q", all[maxPartialLine-8:maxPartialLine+24])
	}
}

func TestLogsSinceTimeBecomesSinceTimeInUTC(t *testing.T) {
	args, err := Args(map[string]string{"context": "dev", "namespace": "apps", "pod": "web-1", "tail": "10", "sinceTime": "2026-12-01T06:12:30.5+03:00"})
	if err != nil || !slices.Contains(args, "--since-time=2026-12-01T03:12:30Z") {
		t.Fatalf("args %v, err %v", args, err)
	}
	for _, bad := range []map[string]string{{"sinceTime": "yesterday"}, {"sinceTime": "2026-12-01T03:12:00Z", "since": "60"}, {"sinceTime": time.Now().Add(time.Hour).Format(time.RFC3339)}, {"sinceTime": "2026-12-01T03:12:00Z --all"}} {
		q := map[string]string{"context": "dev", "namespace": "apps", "pod": "web-1"}
		for k, v := range bad {
			q[k] = v
		}
		if _, err := Args(q); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	m, err := parseMultiLog(map[string]string{"context": "dev", "namespace": "apps", "selector": "app=web", "sinceTime": "2026-12-01T03:12:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if args := m.readerArgs("web-1", "app", time.Time{}); !slices.Contains(args, "--since-time=2026-12-01T03:12:00Z") {
		t.Errorf("reader args %v", args)
	}
	if args := m.readerArgs("web-1", "app", time.Date(2026, 12, 1, 7, 0, 3, 5e8, time.FixedZone("", 3*3600))); slices.Contains(args, "--since-time=2026-12-01T03:12:00Z") || !slices.Contains(args, "--since-time=2026-12-01T04:00:03Z") {
		t.Errorf("a restarted reader goes on at the last line it sent: %v", args)
	}
}
