package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
	"github.com/coder/websocket"
)

// Selector logs follow every pod of a workload at once, like stern: one `kubectl logs` per container,
// every line prefixed with [pod/container], and pods that appear or disappear while the dock is open
// are picked up or dropped. Log text goes out as text frames; the control messages the UI needs
// ({"type":"pods"} and {"type":"reader"}) go out as binary frames, which cannot be mistaken for a log
// line.

// defaultLogPoll is how often the pod list of a selector is read again (testHooks.poll overrides it in tests).
const defaultLogPoll = 10 * time.Second

// A reader whose kubectl ends while its pod still runs (a container restart, a dropped stream) is started
// again after a growing delay, up to maxReaderRestarts times in a row; a new line of the container starts the
// count over (kubectl's own error does not: it would be asked every second for as long as it fails).
// After that it rests, and the pod list says when there is something to read again (worthReading): a
// container that keeps crashing waits up to five minutes for its next start.
const maxReaderRestarts = 5

// readerRest is how long the resting reader of a running container waits for one more try.
const readerRest = time.Minute

func readerRestartDelay(n int) time.Duration { return min(time.Second<<min(n, 4), 15*time.Second) }

type multiLog struct {
	context, namespace, selector string
	container                    string // "" or "*": every container; otherwise that container
	follow, timestamps, previous bool
	tail                         int64
	since                        int64
	sinceTime                    string // kubectl's --since-time value, or ""
	maxReaders                   int
}

func parseMultiLog(query map[string]string) (multiLog, error) {
	get := func(k string) any {
		if v, ok := query[k]; ok {
			return v
		}
		return nil
	}
	var m multiLog
	var err error
	if m.context, err = validate.Text(get("context"), "context"); err != nil {
		return m, err
	}
	if m.namespace, err = validate.Namespace(get("namespace"), false); err != nil {
		return m, err
	}
	if m.namespace == "" {
		return m, apierr.Bad("Choose one namespace for pod logs")
	}
	sel, err := validate.TextOpt(query["selector"], "selector", true, 2000)
	if err != nil {
		return m, err
	}
	if !validate.SelectorRE.MatchString(sel) || strings.Contains(sel, "--") {
		return m, apierr.Bad("Invalid label selector")
	}
	m.selector = sel
	switch c := query["container"]; c {
	case "", "*":
		m.container = ""
	default:
		if m.container, err = validate.Name(c, "container"); err != nil {
			return m, err
		}
	}
	m.follow = query["follow"] != "false"
	m.timestamps = query["timestamps"] == "true"
	if p := query["previous"]; p == "true" {
		m.previous, m.follow = true, false
	} else if p != "" && p != "false" {
		return m, apierr.Bad("Invalid previous-log flag")
	}
	if m.tail, err = validate.Integer(get("tail"), "tail lines", -1, 100000, validate.Fallback(100)); err != nil {
		return m, err
	}
	if query["since"] != "" {
		if m.since, err = validate.Integer(get("since"), "since seconds", 1, 30*86400, nil); err != nil {
			return m, err
		}
	}
	if query["sinceTime"] != "" {
		if m.sinceTime, err = sinceTime(query); err != nil {
			return m, err
		}
	}
	max, err := validate.Integer(get("maxRequests"), "max log requests", 1, 50, validate.Fallback(20))
	if err != nil {
		return m, err
	}
	m.maxReaders = int(max)
	return m, nil
}

// readerArgs is the kubectl command line of one container's reader. A restarted reader goes on after the
// last line it has sent, which is why every line is asked for with its timestamp. --since-time counts in
// whole seconds, so the lines of that second come again and take drops them.
func (m multiLog) readerArgs(pod, container string, after time.Time) []string {
	args := []string{"--context=" + m.context, "--namespace=" + m.namespace, "logs", pod, "--container=" + container, fmt.Sprintf("--follow=%t", m.follow), fmt.Sprintf("--tail=%d", m.tail)}
	switch {
	case !after.IsZero():
		args = append(args, "--since-time="+after.UTC().Format(time.RFC3339))
	case m.since > 0:
		args = append(args, fmt.Sprintf("--since=%ds", m.since))
	case m.sinceTime != "":
		args = append(args, "--since-time="+m.sinceTime)
	}
	args = append(args, "--timestamps=true")
	if m.previous {
		args = append(args, "--previous=true")
	}
	return args
}

type logPod struct {
	Pod        string   `json:"pod"`
	Containers []string `json:"containers"`
	Phase      string   `json:"phase"`
	// Unread names the containers that are not followed: those over the limit and those whose kubectl keeps
	// failing. The dock says so for as long as it lasts.
	Unread []string `json:"unread,omitempty"`
	runs   map[string]containerRun
}

// containerRun is what the pod list says about a container; it changes when the container starts again.
type containerRun struct {
	restarts string
	running  bool
}

type logReader struct {
	pod, container string
	child          server.ChildProc
	buf            string
	last           time.Time // the timestamp of the last line sent
	after          time.Time // last when this kubectl was started: its lines up to there were sent before
	partial, skip  bool      // buf goes on with a line whose beginning was sent, or dropped
	said           string    // how kubectl's own message began the last time it had one
	speaks         bool      // kubectl has said something in this run
	restarts       int       // consecutive restarts without a line of the container
	resting        time.Time // since when it waits for something new to read (zero: it does not)
	run            containerRun
	failed         bool // it rests because kubectl failed, not because the container had no more to say
	stopped        bool // killed on purpose: no restart
	gen            int
}

// take is a piece of the reader's output as the dock gets it: without kubectl's timestamp unless the user
// asked for it, and false for a line that was sent before. What has no timestamp is not from the container
// but from kubectl ("error: You must be logged in to the server"): it goes out as it is, once until the
// container is heard again. more says that the line goes on in the next piece.
func (r *logReader) take(piece string, more, timestamps bool) (string, bool) {
	if r.partial {
		r.partial = more
		return piece, !r.skip
	}
	r.partial, r.skip = more, false
	stamp, text, _ := strings.Cut(piece, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		first := !r.speaks
		r.speaks = true
		if first && piece == r.said {
			r.skip = true
			return "", false
		}
		if first {
			r.said = piece
		}
		return piece, true
	}
	if !at.After(r.after) {
		r.skip = true
		return "", false
	}
	r.last, r.said, r.restarts = at, "", 0
	if timestamps {
		return piece, true
	}
	return text, true
}

// worthReading says whether a resting reader is started again: its container has started since, the pod
// list can be read again after a failure (the network or the sign-in is back), or it has rested long
// enough while the container runs. A container that is not running has nothing more to say.
func (r *logReader) worthReading(now containerRun, relisted bool, rest time.Duration) bool {
	return !r.resting.IsZero() && (now != r.run || relisted || now.running && time.Since(r.resting) >= rest)
}

type multiLogSession struct {
	b      Backend
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	req    multiLog
	tool   string

	wmu sync.Mutex // one websocket write at a time

	mu      sync.Mutex
	pods    map[string]logPod
	readers map[string]*logReader // pod/container
	live    int                   // readers that have not ended
	warned  bool
	sent    string        // the pods frame sent last
	relist  bool          // the last reading of the pod list failed
	idle    chan struct{} // signalled when a reader ends (follow=false sessions finish with the last one)
}

func (s *multiLogSession) writeText(text string) bool {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.conn.Write(s.ctx, websocket.MessageText, []byte(validText([]byte(text)))) == nil
}

func (s *multiLogSession) control(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.conn.Write(s.ctx, websocket.MessageBinary, data) != nil {
		s.cancel()
	}
}

// testHooks replace the log readers' process spawning, the pod list refresh, the reader restart delay and
// the rest after them of one Backend (tests). They were Backend fields before this package moved out.
type testHooks struct {
	spawn        server.ChildSpawner
	poll         time.Duration
	restartDelay func(n int) time.Duration
	rest         time.Duration
}

var hooksByBackend sync.Map // Backend (the *server.Backend) -> *testHooks

func hooksOf(b Backend) *testHooks {
	if v, ok := hooksByBackend.Load(b); ok {
		return v.(*testHooks)
	}
	return &testHooks{}
}

func spawnLogChild(b Backend, command string, args, env []string, hooks server.ChildHooks) (server.ChildProc, error) {
	if spawn := hooksOf(b).spawn; spawn != nil {
		return spawn(command, args, env, hooks)
	}
	return b.SpawnChild(command, args, env, hooks)
}

// maxPartialLine bounds the unfinished line a reader keeps while it waits for a newline; a longer
// one goes out as a line of its own, so a container that never ends a line cannot grow it forever.
const maxPartialLine = 64 * 1024

// emit prefixes complete lines of a reader's output and keeps the unfinished line for the next chunk.
func (s *multiLogSession) emit(r *logReader, gen int, chunk string) {
	s.mu.Lock()
	if r.gen != gen {
		s.mu.Unlock()
		return
	}
	r.buf += chunk
	var out strings.Builder
	for {
		i := strings.IndexByte(r.buf, '\n')
		if i < 0 {
			break
		}
		s.addLine(&out, r, strings.TrimSuffix(r.buf[:i], "\r"), false)
		r.buf = r.buf[i+1:]
	}
	for len(r.buf) >= maxPartialLine {
		// Cut between characters: the socket's text frames must stay valid UTF-8.
		cut := maxPartialLine
		for cut > maxPartialLine-utf8.UTFMax && (cut == len(r.buf) || !utf8.RuneStart(r.buf[cut])) {
			cut--
		}
		s.addLine(&out, r, r.buf[:cut], true)
		r.buf = r.buf[cut:]
	}
	s.mu.Unlock()
	s.sendLines(out.String())
}

// flush sends the line a reader's kubectl ended in. A stream that broke off (a code other than 0) may
// have cut the line short: it does not count as sent, so the next kubectl brings it whole.
func (s *multiLogSession) flush(r *logReader, gen int, code int) {
	s.mu.Lock()
	if r.gen != gen || r.buf == "" {
		s.mu.Unlock()
		return
	}
	var out strings.Builder
	last := r.last
	s.addLine(&out, r, r.buf, false)
	if code != 0 {
		r.last = last
	}
	r.buf = ""
	s.mu.Unlock()
	s.sendLines(out.String())
}

// addLine adds one line of a reader to out, unless it was sent before (requires s.mu).
func (s *multiLogSession) addLine(out *strings.Builder, r *logReader, piece string, more bool) {
	if text, ok := r.take(piece, more, s.req.timestamps); ok {
		out.WriteString("[" + r.pod + "/" + r.container + "] " + text + "\n")
	}
}

func (s *multiLogSession) sendLines(text string) {
	if text != "" && !s.writeText(text) {
		s.cancel()
	}
}

// startReader launches kubectl logs for one container (requires s.mu is NOT held).
func (s *multiLogSession) startReader(pod, container string) {
	key := pod + "/" + container
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	r := s.readers[key]
	if r == nil {
		r = &logReader{pod: pod, container: container}
		s.readers[key] = r
	}
	r.gen++
	gen := r.gen
	r.stopped, r.buf, r.partial, r.speaks, r.after, r.resting = false, "", false, false, r.last, time.Time{}
	args := s.req.readerArgs(pod, container, r.after)
	s.live++
	s.mu.Unlock()
	hooks := server.ChildHooks{
		Output: func(chunk string) { s.emit(r, gen, chunk) },
		Exited: func(code int) { s.readerExited(r, gen, code) },
	}
	child, err := spawnLogChild(s.b, s.tool, args, s.b.KubeEnv(), hooks)
	if err != nil {
		s.writeText(fmt.Sprintf("[%s/%s] could not start kubectl logs: %s\n", pod, container, apierr.ShortError(err)))
		s.mu.Lock()
		s.live--
		delete(s.readers, key)
		s.mu.Unlock()
		s.signalIdle()
		return
	}
	s.mu.Lock()
	r.child = child
	stopped := r.stopped || s.ctx.Err() != nil
	s.mu.Unlock()
	if stopped {
		child.Kill()
	}
	s.control(map[string]any{"type": "reader", "pod": pod, "container": container, "state": "started"})
}

func (s *multiLogSession) readerExited(r *logReader, gen int, code int) {
	s.flush(r, gen, code)
	s.mu.Lock()
	if r.gen != gen {
		s.mu.Unlock()
		return
	}
	pod, running := s.pods[r.pod]
	again := s.req.follow && !r.stopped && s.ctx.Err() == nil && running && pod.Phase == "Running"
	delay := time.Duration(0)
	if again && r.restarts == maxReaderRestarts {
		again, r.resting, r.run, r.failed = false, time.Now(), pod.runs[r.container], code != 0
	} else if again {
		delay = readerDelay(s.b, r.restarts)
		r.restarts++
	}
	s.live-- // a restart is counted again by startReader
	s.mu.Unlock()
	s.control(map[string]any{"type": "reader", "pod": r.pod, "container": r.container, "state": "ended", "code": code})
	if again {
		time.AfterFunc(delay, func() {
			s.mu.Lock()
			pod, running := s.pods[r.pod]
			ok := r.gen == gen && !r.stopped && s.ctx.Err() == nil && running && pod.Phase == "Running"
			s.mu.Unlock()
			if ok {
				s.startReader(r.pod, r.container)
			}
		})
		return
	}
	s.signalIdle()
}

func (s *multiLogSession) signalIdle() {
	select {
	case s.idle <- struct{}{}:
	default:
	}
}

func podsOf(doc kobj.Obj) []logPod {
	var out []logPod
	for _, it := range kobj.ListOf(doc["items"]) {
		item := kobj.ObjOf(it)
		meta := kobj.ObjOf(item["metadata"])
		name := kobj.StrOf(meta["name"])
		if name == "" {
			continue
		}
		containers := []string{}
		for _, c := range kobj.ListOf(kobj.ObjOf(item["spec"])["containers"]) {
			if n := kobj.StrOf(kobj.ObjOf(c)["name"]); n != "" {
				containers = append(containers, n)
			}
		}
		status := kobj.ObjOf(item["status"])
		runs := map[string]containerRun{}
		for _, c := range kobj.ListOf(status["containerStatuses"]) {
			c := kobj.ObjOf(c)
			runs[kobj.StrOf(c["name"])] = containerRun{restarts: fmt.Sprint(c["restartCount"]), running: kobj.ObjOf(c["state"])["running"] != nil}
		}
		out = append(out, logPod{Pod: name, Containers: containers, Phase: kobj.StrOf(status["phase"]), runs: runs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pod < out[j].Pod })
	return out
}

// sync reads the pod list, starts readers for new pods and containers and for resting ones that have
// something to read again, and stops readers of pods that are gone. It reports whether the list could be read.
func (s *multiLogSession) sync() error {
	doc, err := s.b.ListObjects(s.ctx, s.req.context, "pods", s.req.namespace, server.ListOptions{LabelSelector: s.req.selector})
	relisted := s.relist
	s.relist = err != nil
	if err != nil {
		return err
	}
	pods := podsOf(doc)
	byName := map[string]logPod{}
	for _, p := range pods {
		byName[p.Pod] = p
	}
	s.mu.Lock()
	s.pods = byName
	var gone []server.ChildProc
	for key, r := range s.readers {
		if _, ok := byName[r.pod]; !ok {
			r.stopped = true
			if r.child != nil {
				gone = append(gone, r.child)
			}
			delete(s.readers, key)
		}
	}
	// What to start, and what is not followed.
	var start []logSource
	over := false
	followed, unread := len(s.readers), map[string][]string{}
	for _, c := range s.req.sources(pods) {
		r := s.readers[c.pod+"/"+c.container]
		switch {
		case r == nil && followed >= s.req.maxReaders:
			over = true
			unread[c.pod] = append(unread[c.pod], c.container)
		case r == nil:
			followed++
			start = append(start, c)
		case !r.resting.IsZero():
			if r.failed {
				unread[c.pod] = append(unread[c.pod], c.container)
			}
			if r.worthReading(byName[c.pod].runs[c.container], relisted, readerRestOf(s.b)) {
				start = append(start, c)
			}
		}
	}
	s.mu.Unlock()
	for _, child := range gone {
		child.Kill()
	}
	items := make([]logPod, 0, len(pods))
	for _, p := range pods {
		p.Unread = unread[p.Pod]
		items = append(items, p)
	}
	frame := map[string]any{"type": "pods", "items": items}
	if data, err := json.Marshal(frame); err == nil && string(data) != s.sent {
		s.sent = string(data)
		s.control(frame)
	}
	if over && !s.warned {
		s.warned = true
		s.writeText(fmt.Sprintf("[rubban] Following the first %d containers; the others are not shown.\n", s.req.maxReaders))
	}
	for _, c := range start {
		s.startReader(c.pod, c.container)
	}
	return nil
}

// logSource is one container whose log the session reads.
type logSource struct{ pod, container string }

// sources lists the containers to read, the most wanted first in case there are more than the limit: pods
// that run before finished ones, and the first container of every pod before the second of any, so that a
// sidecar is left out before a pod is. Pods that have not started have no log yet; finished pods are read
// once, from the tail.
func (m multiLog) sources(pods []logPod) []logSource {
	var out []logSource
	for _, running := range []bool{true, false} {
		for i, more := 0, true; more; i++ {
			more = false
			for _, p := range pods {
				if p.Phase == "Pending" || p.Phase == "" || (p.Phase == "Running") != running || i >= len(p.Containers) {
					continue
				}
				more = true
				if m.container == "" || p.Containers[i] == m.container {
					out = append(out, logSource{p.Pod, p.Containers[i]})
				}
			}
		}
	}
	return out
}

// run drives the session until the socket closes, or (follow=false) until every reader ended.
func (s *multiLogSession) run() error {
	if err := s.sync(); err != nil {
		return err
	}
	if !s.req.follow {
		for {
			s.mu.Lock()
			done := s.live <= 0
			s.mu.Unlock()
			if done {
				return nil
			}
			select {
			case <-s.idle:
			case <-s.ctx.Done():
				return nil
			}
		}
	}
	interval := hooksOf(s.b).poll
	if interval <= 0 {
		interval = defaultLogPoll
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case <-ticker.C:
			// A failed poll is retried on the next tick; the readers keep running.
			_ = s.sync()
		}
	}
}

func (s *multiLogSession) killAll() {
	s.mu.Lock()
	var children []server.ChildProc
	for _, r := range s.readers {
		r.stopped = true
		if r.child != nil {
			children = append(children, r.child)
		}
	}
	s.mu.Unlock()
	for _, c := range children {
		c.Kill()
	}
}

func serveMultiLogs(b Backend, conn *websocket.Conn, ctx context.Context, cancel context.CancelFunc, query map[string]string) {
	fail := func(code websocket.StatusCode, reason string, err error) {
		_ = conn.Write(ctx, websocket.MessageText, []byte("[error] "+apierr.ShortError(err)+"\n"))
		_ = conn.Close(code, reason)
	}
	req, err := parseMultiLog(query)
	if err != nil {
		fail(websocket.StatusPolicyViolation, "Invalid log request", err)
		return
	}
	tool, err := b.RequireTool("kubectl")
	if err != nil {
		fail(websocket.StatusPolicyViolation, "Invalid log request", err)
		return
	}
	s := &multiLogSession{b: b, conn: conn, ctx: ctx, cancel: cancel, req: req, tool: tool, pods: map[string]logPod{}, readers: map[string]*logReader{}, idle: make(chan struct{}, 1)}
	// Reading drives close detection; closing the socket ends every reader.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()
	defer s.killAll()
	if err := s.run(); err != nil {
		if ctx.Err() == nil {
			noteLogAuth(b, err, req.context)
			fail(websocket.StatusInternalError, "Log command failed", err)
		}
		return
	}
	if ctx.Err() != nil {
		_ = conn.CloseNow()
		return
	}
	_ = conn.Close(websocket.StatusNormalClosure, "Log stream ended")
}

// noteLogAuth records expired credentials found while listing pods for a log stream.
func noteLogAuth(b Backend, err error, kubeContext string) {
	b.TagCredentials(server.LiveProblem(err), kubeContext)
}

func readerDelay(b Backend, n int) time.Duration {
	if delay := hooksOf(b).restartDelay; delay != nil {
		return delay(n)
	}
	return readerRestartDelay(n)
}

func readerRestOf(b Backend) time.Duration {
	if rest := hooksOf(b).rest; rest > 0 {
		return rest
	}
	return readerRest
}
