package logs

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
)

// fakeKubelet answers `kubectl logs` for the one container of a pod the way kubelet does: the log is that
// of the running container, or of the last one that ran until the next one starts; --tail counts from its
// end, --since-time keeps the lines of that second; a stream that follows ends when the container does.
type fakeKubelet struct {
	mu       sync.Mutex
	log      []string // stamped lines of the container that runs or ran last
	restarts int
	running  bool
	clock    time.Time
	open     []*kubeletStream
	runs     [][]string // the arguments of every kubectl started
	broken   bool       // kubectl fails, with this message
	message  string
}

// kubeletStream is one kubectl: what it prints arrives in order, and its exit last.
type kubeletStream struct {
	mu    sync.Mutex
	queue chan string
	ended bool
	code  int
}

func newKubeletStream(hooks server.ChildHooks) *kubeletStream {
	c := &kubeletStream{queue: make(chan string, 1000)}
	go func() {
		for text := range c.queue {
			hooks.Output(text)
		}
		hooks.Exited(c.code)
	}()
	return c
}

func (c *kubeletStream) say(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ended && text != "" {
		c.queue <- text
	}
}

func (c *kubeletStream) end(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ended {
		c.ended, c.code = true, code
		close(c.queue)
	}
}

func (c *kubeletStream) Kill() { c.end(-1) }

func newFakeKubelet() *fakeKubelet {
	return &fakeKubelet{clock: time.Date(2026, 12, 28, 10, 0, 0, 100, time.UTC)}
}

// start is a container start: a new, empty log.
func (k *fakeKubelet) start() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.log, k.running = nil, true
}

// write is a line of the running container, a tenth of a second after the one before.
func (k *fakeKubelet) write(text string) {
	k.mu.Lock()
	k.clock = k.clock.Add(100 * time.Millisecond)
	line := k.clock.Format(time.RFC3339Nano) + " " + text + "\n"
	k.log = append(k.log, line)
	for _, c := range k.open {
		c.say(line)
	}
	k.mu.Unlock()
}

// crash ends the container and every stream that follows it; the next start is `wait` away.
func (k *fakeKubelet) crash(wait time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.open {
		c.end(0)
	}
	k.open, k.running = nil, false
	k.restarts++
	k.clock = k.clock.Add(wait)
}

// drop breaks every open stream off, as a lost connection does; the container goes on.
func (k *fakeKubelet) drop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.open {
		c.end(1)
	}
	k.open = nil
}

// setBroken makes every kubectl fail, with a message or without, or work again.
func (k *fakeKubelet) setBroken(broken bool, message string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.broken, k.message = broken, message
}

func (k *fakeKubelet) spawn(_ string, args, _ []string, hooks server.ChildHooks) (server.ChildProc, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.runs = append(k.runs, args)
	c := newKubeletStream(hooks)
	if k.broken {
		c.say(k.message)
		c.end(1)
		return c, nil
	}
	lines := k.log
	since := time.Time{}
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--tail="); ok {
			if n, _ := strconv.Atoi(v); n >= 0 && n < len(lines) {
				lines = lines[len(lines)-n:]
			}
		}
		if v, ok := strings.CutPrefix(a, "--since-time="); ok {
			since, _ = time.Parse(time.RFC3339, v)
		}
		if v, ok := strings.CutPrefix(a, "--since="); ok {
			d, _ := time.ParseDuration(v)
			since = k.clock.Add(-d)
		}
	}
	var out strings.Builder
	for _, line := range lines {
		stamp, text, _ := strings.Cut(line, " ")
		if at, _ := time.Parse(time.RFC3339Nano, stamp); at.Before(since) {
			continue
		}
		if slices.Contains(args, "--timestamps=true") {
			text = line
		}
		out.WriteString(text)
	}
	c.say(out.String())
	if k.running {
		k.open = append(k.open, c)
	} else {
		c.end(0)
	}
	return c, nil
}

func (k *fakeKubelet) started() int { k.mu.Lock(); defer k.mu.Unlock(); return len(k.runs) }

// pod is web-1 as the API server lists it.
func (k *fakeKubelet) pod() map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	state := map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
	if k.running {
		state = map[string]any{"running": map[string]any{}}
	}
	p := pod("web-1", "Running", "app")
	p["status"].(map[string]any)["containerStatuses"] = []any{map[string]any{"name": "app", "restartCount": float64(k.restarts), "state": state}}
	return p
}

// quiet waits until no kubectl has been started for a while (three seconds at most) and says how many
// there were.
func (k *fakeKubelet) quiet() int {
	n, deadline := k.started(), time.Now().Add(3*time.Second)
	for still := 0; still < 12 && time.Now().Before(deadline); still++ {
		time.Sleep(10 * time.Millisecond)
		if now := k.started(); now != n {
			n, still = now, 0
		}
	}
	return n
}

// followed is a session that follows web-1 on the kubelet, with the first reader running.
func followed(t *testing.T, k *fakeKubelet, extra ...string) (*logBackend, *logClient) {
	t.Helper()
	k.start()
	lb := newLogBackend(t, k.pod())
	lb.hooks.spawn = k.spawn
	lc := lb.dial(logQuery(extra...))
	fwdWaitFor(t, "a reader", func() bool { return k.started() == 1 })
	return lb, lc
}

func TestMultiLogsShowEveryRunOfACrashLoopingContainerOnce(t *testing.T) {
	k := newFakeKubelet()
	lb, lc := followed(t, k)
	var want strings.Builder
	for run := 1; run <= 4; run++ {
		if run > 1 {
			k.start()
		}
		for _, text := range []string{"starting run " + strconv.Itoa(run), "panic: boom"} {
			k.write(text)
			fmt.Fprintf(&want, "[web-1/app] %s\n", text)
		}
		k.crash(5 * time.Minute) // what kubelet waits between the starts of a container that keeps crashing
		lb.setPods(k.pod())
		fwdWaitFor(t, fmt.Sprintf("run %d in the dock", run), func() bool { return strings.Contains(lc.all(), "starting run "+strconv.Itoa(run)+"\n") })
		k.quiet() // the reader looks for more for a while, then rests until the container starts again
	}
	if lc.all() != want.String() {
		t.Fatalf("the dock shows\n%swant\n%s", lc.all(), want.String())
	}
	if n := k.quiet(); n > 4*(1+maxReaderRestarts) {
		t.Errorf("%d kubectl runs for four runs of the container", n)
	}
}

func TestMultiLogsGoOnAfterTheLastLineWhenAStreamDrops(t *testing.T) {
	k := newFakeKubelet()
	lb, lc := followed(t, k)
	lb.hooks.restartDelay = func(int) time.Duration { return 60 * time.Millisecond }
	k.write("one")
	k.write("two")
	fwdWaitFor(t, "the first lines", func() bool { return strings.Contains(lc.all(), "two\n") })
	k.drop()
	k.write("three") // while nobody reads
	fwdWaitFor(t, "the line of the gap", func() bool { return strings.Contains(lc.all(), "three\n") })
	k.write("four")
	fwdWaitFor(t, "the next line", func() bool { return strings.Contains(lc.all(), "four\n") })
	if want := "[web-1/app] one\n[web-1/app] two\n[web-1/app] three\n[web-1/app] four\n"; lc.all() != want {
		t.Fatalf("the dock shows\n%swant\n%s", lc.all(), want)
	}
}

func TestMultiLogsKeepKubectlsTimestampsOnlyWhenTheyAreAskedFor(t *testing.T) {
	k := newFakeKubelet()
	_, lc := followed(t, k, "timestamps", "true")
	k.write("2026-12-28T10:00:00Z the container's own time")
	fwdWaitFor(t, "the line", func() bool { return strings.Contains(lc.all(), "own time\n") })
	if want := "[web-1/app] 2026-12-28T10:00:00.1000001Z 2026-12-28T10:00:00Z the container's own time\n"; lc.all() != want {
		t.Fatalf("%q", lc.all())
	}
	k = newFakeKubelet()
	_, lc = followed(t, k)
	k.write("2026-12-28T10:00:00Z the container's own time")
	k.write("")
	fwdWaitFor(t, "the lines", func() bool { return strings.Count(lc.all(), "\n") == 2 })
	if want := "[web-1/app] 2026-12-28T10:00:00Z the container's own time\n[web-1/app] \n"; lc.all() != want {
		t.Fatalf("%q", lc.all())
	}
}

func TestMultiLogsTryARestingReaderAgain(t *testing.T) {
	// The container runs and kubectl fails, as when its node cannot be reached: one more try per rest.
	k := newFakeKubelet()
	lb, lc := followed(t, k)
	lb.hooks.rest = 400 * time.Millisecond
	k.write("before")
	fwdWaitFor(t, "the first line", func() bool { return strings.Contains(lc.all(), "before\n") })
	k.setBroken(true, "")
	k.drop()
	rested := k.quiet()
	fwdWaitFor(t, "a try after the rest", func() bool { return k.started() == rested+1 })
	k.setBroken(false, "")
	k.write("after")
	fwdWaitFor(t, "the line that was missed", func() bool { return strings.Contains(lc.all(), "[web-1/app] after\n") })

	// The whole cluster was out of reach: the reader does not wait for its rest once the pods are listed again.
	lb.hooks.rest = time.Hour
	k.setBroken(true, "")
	k.drop()
	lb.setFail("Unable to connect to the server: dial tcp 10.0.0.1:443: i/o timeout")
	rested = k.quiet()
	k.setBroken(false, "")
	k.write("back")
	time.Sleep(60 * time.Millisecond)
	if n := k.started(); n != rested {
		t.Fatalf("%d kubectl started while the pods cannot be listed", n-rested)
	}
	lb.setFail("")
	fwdWaitFor(t, "the line of the time without a connection", func() bool { return strings.Contains(lc.all(), "[web-1/app] back\n") })
}

func TestALineCutShortByABrokenStreamComesWholeWithTheNextOne(t *testing.T) {
	stamped := func(second int, text string) string { return fmt.Sprintf("2026-12-28T10:00:%02d.5Z %s", second, text) }
	for name, c := range map[string]struct {
		code int
		want string
	}{
		"the connection broke":                  {1, "[web-1/app] one\n[web-1/app] tw\n[web-1/app] two\n[web-1/app] three\n"},
		"the container ended without a newline": {0, "[web-1/app] one\n[web-1/app] tw\n[web-1/app] three\n"},
	} {
		lb := newLogBackend(t, pod("web-1", "Running", "app"))
		lc := lb.dial(logQuery())
		fwdWaitFor(t, "a reader", func() bool { return lb.spawner.count() == 1 })
		lb.spawner.child(0).say(stamped(1, "one\n") + stamped(2, "tw"))
		lb.spawner.child(0).exit(c.code)
		fwdWaitFor(t, "the next reader", func() bool { return lb.spawner.count() == 2 })
		lb.spawner.child(1).say(stamped(2, "two\n") + stamped(3, "three\n"))
		fwdWaitFor(t, "its lines", func() bool { return strings.Contains(lc.all(), "three\n") })
		if lc.all() != c.want {
			t.Errorf("%s: %q, want %q", name, lc.all(), c.want)
		}
	}
}

func TestALongLineSentBeforeIsDroppedInAllItsPieces(t *testing.T) {
	lb := newLogBackend(t, pod("web-1", "Running", "app"))
	lc := lb.dial(logQuery())
	fwdWaitFor(t, "a reader", func() bool { return lb.spawner.count() == 1 })
	long := "2026-12-28T10:00:01.5Z " + strings.Repeat("x", 2*maxPartialLine) + "\n"
	lb.spawner.child(0).say(long)
	fwdWaitFor(t, "the long line", func() bool { return strings.Count(lc.all(), "x") == 2*maxPartialLine })
	sent := lc.all()
	if strings.Contains(sent, "2026") {
		t.Fatal("the timestamp was not asked for")
	}
	lb.spawner.child(0).exit(0)
	fwdWaitFor(t, "the next reader", func() bool { return lb.spawner.count() == 2 })
	lb.spawner.child(1).say(long + "2026-12-28T10:00:01.6Z next\n")
	fwdWaitFor(t, "the next line", func() bool { return strings.Contains(lc.all(), "next\n") })
	if lc.all() != sent+"[web-1/app] next\n" {
		t.Fatalf("%d characters were sent again", len(lc.all())-len(sent))
	}
}

func TestAReaderWhoseKubectlFailsBacksOffAndSaysWhyOnce(t *testing.T) {
	const refused = "error: You must be logged in to the server (Unauthorized)"
	k := newFakeKubelet()
	lb, lc := followed(t, k)
	var mu sync.Mutex
	var waits []int
	lb.hooks.restartDelay = func(n int) time.Duration {
		mu.Lock()
		defer mu.Unlock()
		waits = append(waits, n)
		return time.Millisecond
	}
	k.write("before")
	fwdWaitFor(t, "the first line", func() bool { return strings.Contains(lc.all(), "before\n") })
	k.setBroken(true, refused+"\n")
	k.drop()
	if n := k.quiet(); n != 1+maxReaderRestarts {
		t.Fatalf("%d kubectl runs, want the first and %d restarts", n, maxReaderRestarts)
	}
	mu.Lock()
	if !slices.Equal(waits, []int{0, 1, 2, 3, 4}) {
		t.Errorf("the waits did not grow: %v", waits)
	}
	mu.Unlock()
	if n := strings.Count(lc.all(), refused); n != 1 {
		t.Errorf("the same message is in the dock %d times", n)
	}
	// The dock is told that the container is not followed, for as long as that lasts.
	unread := func() any {
		frames := lc.controls("pods")
		return frames[len(frames)-1]["items"].([]any)[0].(map[string]any)["unread"]
	}
	fwdWaitFor(t, "the container listed as not followed", func() bool { return fmt.Sprint(unread()) == "[app]" })
	// Working again and then failing the same way is news.
	k.setBroken(false, "")
	k.write("after")
	lb.setFail("Unauthorized")
	time.Sleep(60 * time.Millisecond)
	lb.setFail("")
	fwdWaitFor(t, "the line written meanwhile", func() bool { return strings.Contains(lc.all(), "[web-1/app] after\n") })
	fwdWaitFor(t, "the container followed again", func() bool { return unread() == nil })
	k.setBroken(true, refused+"\n")
	k.drop()
	fwdWaitFor(t, "the message again", func() bool { return strings.Count(lc.all(), refused) == 2 })
}
