// Package forwards runs `kubectl port-forward` children and the embedded consoles in front of
// them: GET/POST/DELETE /api/forwards and the console proxy used by the RabbitMQ feature.
package forwards

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/procutil"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Port forwards are `kubectl port-forward` children. An embedded console (see embedproxy.go) sits
// in front of one: the proxy keeps its port - the iframe's origin - for as long as the console is
// open, while the kubectl behind it is restarted on the next request when it dies (kubectl exits
// with "lost connection to pod" when the API server stalls), so the page keeps working instead of
// needing a reconnect.
//
// The state lives in fwdState, found through stateOf. The state registers a hook with
// Backend.TrackRun, which Backend.Close calls, so Close also stops the forwards and closes the
// consoles.

// Backend is what this package needs from the server.
type Backend interface {
	server.Lifecycle
	server.Tools
	server.Processes
	server.Children
	server.Host
	server.Identities
}

var fwdReadyRE = regexp.MustCompile(`Forwarding from (?:127\.0\.0\.1|\[::1\]):(\d+)`)

// Spec identifies the forwarded target.
type Spec struct {
	Context, Namespace, Resource, Name string
	RemotePort                         int
}

// portForward is one kubectl port-forward. Fields are guarded by fwdState.mu.
//
// A forward created from the Port Forwarding page or a row menu (keep) is restarted by Rubban when
// kubectl dies and is restored, with its local port, when Rubban starts. Console forwards (keep
// false) are restarted lazily by the console proxy instead and never written to disk.
type portForward struct {
	id        string
	spec      Spec
	localPort int
	status    string // starting, ready, error, stopped
	err       string
	createdAt string
	child     server.ChildProc
	log       string
	done      chan struct{} // closed once the current child has exited (or never started)

	keep       bool
	gen        int       // counts launches; callbacks of an older child are ignored
	restarts   int       // times Rubban started kubectl again
	fails      int       // consecutive failures, reset after a minute of being ready
	retrying   bool      // a restart is scheduled
	lastError  string    // last line kubectl printed before it failed
	startedAt  time.Time // when the current child was launched
	readyAt    time.Time // when the current child became ready
	timer      *time.Timer
	probe      bool   // check that the local port is free before the first launch (restored forwards)
	restarting bool   // a manual restart is in progress
	server     string // the server behind the context name when the user started it (ServerAt)
	held       bool   // not restarted by itself: the context name now means another server
}

func (f *portForward) active() bool { return f.status == "starting" || f.status == "ready" }

// holdsPort reports whether the forward owns its local port: it runs, or waits to be restarted.
func (f *portForward) holdsPort() bool { return f.active() || f.retrying }

const (
	fwdMaxFailures = 10
	fwdStableAfter = 60 * time.Second
)

// fwdBackoff is the wait before restart number n (1, 2, 4 … 30 seconds).
func fwdBackoff(failures int) time.Duration {
	d := time.Second << min(max(failures-1, 0), 5)
	return min(d, 30*time.Second)
}

// fwdConsole is one embedded console and the forward behind it.
type fwdConsole struct {
	forward    *portForward
	embed      *embedProxy
	restarting *fwdRestart
}

// fwdRestart lets every request that arrives while a forward is being restarted share that restart.
type fwdRestart struct {
	done chan struct{}
	port int
	err  error
}

type fwdState struct {
	b       Backend
	mu      sync.Mutex
	list    []*portForward
	console map[string]*fwdConsole
	closed  bool
	quit    chan struct{} // closed by shutdown: ends the waits of held forwards
	// spawn replaces process spawning (tests); nil uses the real kubectl.
	spawn server.ChildSpawner
	// backoff and portFree replace the restart delay and the local-port probe (tests).
	backoff  func(failures int) time.Duration
	portFree func(port int) bool

	persistMu sync.Mutex // serialises writes of forwards.json; taken before mu
}

var fwdStates sync.Map // Backend -> *fwdState

// UseSpawner replaces the kubectl child processes of b's forwards with spawn. Tests of the features
// that open consoles (rabbitmq) use it to fake kubectl port-forward.
func UseSpawner(b Backend, spawn server.ChildSpawner) { stateOf(b).spawn = spawn }

// stateOf returns the backend's forward state, creating it on first use.
func stateOf(b Backend) *fwdState {
	if v, ok := fwdStates.Load(b); ok {
		return v.(*fwdState)
	}
	s := &fwdState{b: b, console: map[string]*fwdConsole{}, quit: make(chan struct{})}
	if actual, loaded := fwdStates.LoadOrStore(b, s); loaded {
		return actual.(*fwdState)
	}
	// Backend.Close cancels every tracked run; this one shuts the forwards down.
	b.TrackRun(s.shutdown)
	return s
}

// shutdown marks every forward stopped, kills its kubectl and closes every console.
func (s *fwdState) shutdown() {
	s.mu.Lock()
	if !s.closed {
		close(s.quit)
	}
	s.closed = true
	forwards := s.list
	consoles := s.console
	s.list, s.console = nil, map[string]*fwdConsole{}
	for _, f := range forwards {
		f.status, f.retrying = "stopped", false
		if f.timer != nil {
			f.timer.Stop()
		}
	}
	s.mu.Unlock()
	fwdStates.Delete(s.b)
	for _, f := range forwards {
		if f.child != nil {
			f.child.Kill()
		}
	}
	for _, c := range consoles {
		c.embed.close()
	}
}

func fwdNewID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

type fwdView struct {
	ID         string `json:"id"`
	Context    string `json:"context"`
	Namespace  string `json:"namespace"`
	Resource   string `json:"resource"`
	Name       string `json:"name"`
	LocalPort  int    `json:"localPort"`
	RemotePort int    `json:"remotePort"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	CreatedAt  string `json:"createdAt"`
	EmbedPort  int    `json:"embedPort,omitempty"`
	Restarts   int    `json:"restarts"`
	Retrying   bool   `json:"retrying,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	Keep       bool   `json:"keep"`
	StartedAt  string `json:"startedAt,omitempty"`
	// ServerChanged: the context name now points at another server; this kubectl is still
	// connected to the one it was started against.
	ServerChanged bool `json:"serverChanged,omitempty"`
}

// viewLocked requires s.mu.
func (s *fwdState) viewLocked(f *portForward) fwdView {
	v := fwdView{ID: f.id, Context: f.spec.Context, Namespace: f.spec.Namespace, Resource: f.spec.Resource, Name: f.spec.Name,
		LocalPort: f.localPort, RemotePort: f.spec.RemotePort, Status: f.status, Error: f.err, CreatedAt: f.createdAt,
		Restarts: f.restarts, Retrying: f.retrying, LastError: f.lastError, Keep: f.keep}
	if !f.startedAt.IsZero() {
		v.StartedAt = f.startedAt.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	if f.active() || f.held {
		// Marked only while the name means another server than at launch: switched back, it is not.
		if now, _ := s.b.ServerAt(f.spec.Context); f.server == "" {
			f.server = now // launched before the first reading of the kubeconfig
		} else {
			v.ServerChanged = now != "" && now != f.server
		}
	}
	for _, c := range s.console {
		if c.forward.id == f.id {
			v.EmbedPort = c.embed.port
			break
		}
	}
	return v
}

func (s *fwdState) views() []fwdView {
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]fwdView, 0, len(s.list))
	for _, f := range s.list {
		views = append(views, s.viewLocked(f))
	}
	return views
}

func (s *fwdState) findLocked(id string) *portForward {
	for _, f := range s.list {
		if f.id == id {
			return f
		}
	}
	return nil
}

func (s *fwdState) removeLocked(id string) {
	for i, f := range s.list {
		if f.id == id {
			s.list = append(s.list[:i:i], s.list[i+1:]...)
			return
		}
	}
}

func forwardArgs(spec Spec, localPort int) []string {
	args := []string{"--context=" + spec.Context}
	if spec.Namespace != "" {
		args = append(args, "--namespace="+spec.Namespace)
	}
	target := ""
	if localPort != 0 {
		target = fmt.Sprint(localPort)
	}
	return append(args, "port-forward", spec.Resource+"/"+spec.Name, fmt.Sprintf("%s:%d", target, spec.RemotePort), "--address=127.0.0.1")
}

// start spawns kubectl port-forward. localPort 0 lets kubectl choose a free port; the chosen port is
// read from its output. keep marks a forward the user created: it survives kubectl dying and a restart
// of Rubban.
func (s *fwdState) start(spec Spec, localPort int, keep bool) (*portForward, error) {
	return s.startOrReuse(spec, localPort, keep, false)
}

// startOrReuse is start; with reuse, a live forward to the same target is returned instead of a new
// one, checked under the same lock as the start so concurrent callers share one kubectl.
func (s *fwdState) startOrReuse(spec Spec, localPort int, keep, reuse bool) (*portForward, error) {
	b := s.b
	if b.IsClosed() {
		return nil, apierr.New("Backend is closed", 503)
	}
	if _, err := b.RequireTool("kubectl"); err != nil {
		return nil, err
	}
	f := &portForward{id: fwdNewID(), spec: spec, localPort: localPort, createdAt: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), keep: keep}
	f.server, _ = b.ServerAt(spec.Context)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, apierr.New("Backend is closed", 503)
	}
	if reuse {
		for _, item := range s.list {
			if item.spec == spec && item.active() {
				return item, nil
			}
		}
	}
	if localPort != 0 {
		for _, other := range s.list {
			if other.localPort == localPort && other.holdsPort() {
				return nil, apierr.New("This local port already has a Rubban forward", 409)
			}
		}
	}
	s.list = append(s.list, f)
	s.launchLocked(f)
	return f, nil
}

// launchLocked starts kubectl for f (requires s.mu). A failure to start is recorded like a crash.
func (s *fwdState) launchLocked(f *portForward) {
	b := s.b
	f.gen++
	gen := f.gen
	if f.child != nil {
		// Never leave a kubectl behind that holds the local port.
		old := f.child
		f.child = nil
		go old.Kill()
	}
	f.status, f.err, f.log, f.retrying = "starting", "", "", false
	f.startedAt, f.readyAt = time.Now(), time.Time{}
	done := make(chan struct{})
	f.done = done
	finish := sync.OnceFunc(func() { close(done) })
	fail := func(message string) {
		f.status, f.err, f.lastError = "error", message, lastLine(message)
		finish()
		s.failedLocked(f)
	}
	tool, err := b.RequireTool("kubectl")
	if err != nil {
		fail(apierr.ShortError(err))
		return
	}
	if f.localPort != 0 && (f.restarts > 0 || f.probe) && !s.portIsFree(f.localPort) {
		fail(fmt.Sprintf("local port %d is in use", f.localPort))
		return
	}
	hooks := server.ChildHooks{
		Output: func(chunk string) { s.output(f, gen, chunk) },
		Exited: func(code int) { defer finish(); s.exited(f, gen, code) },
	}
	spawn := s.spawn
	if spawn == nil {
		spawn = b.SpawnChild
	}
	child, err := spawn(tool, forwardArgs(f.spec, f.localPort), b.KubeEnv(), hooks)
	if err != nil {
		fail(apierr.ShortError(err))
		return
	}
	f.child = child
}

func (s *fwdState) portIsFree(port int) bool {
	if s.portFree != nil {
		return s.portFree(port)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(strings.ToValidUTF8(text, "")), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (s *fwdState) output(f *portForward, gen int, chunk string) {
	s.mu.Lock()
	if f.gen != gen {
		s.mu.Unlock()
		return
	}
	log := f.log + chunk
	if len(log) > 8000 {
		log = log[len(log)-8000:]
	}
	f.log = log
	learned := false
	if m := fwdReadyRE.FindStringSubmatch(log); m != nil && f.status == "starting" {
		f.status, f.readyAt = "ready", time.Now()
		if f.localPort == 0 {
			fmt.Sscan(m[1], &f.localPort)
			learned = f.keep
		}
	}
	s.mu.Unlock()
	if learned {
		// A restart (and the next launch of Rubban) reuses the port kubectl picked.
		s.persist()
	}
}

func (s *fwdState) exited(f *portForward, gen int, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.gen != gen || f.status == "stopped" {
		return
	}
	if code == 0 {
		f.status = "stopped"
		return
	}
	f.status = "error"
	f.err = strings.TrimSpace(strings.ToValidUTF8(f.log, ""))
	if f.err == "" {
		f.err = fmt.Sprintf("kubectl port-forward exited with code %d", code)
	}
	f.lastError = lastLine(f.err)
	s.failedLocked(f)
}

// failedLocked schedules the next restart of a kept forward, or gives up after fwdMaxFailures
// consecutive failures (requires s.mu).
func (s *fwdState) failedLocked(f *portForward) {
	if !f.keep || s.closed {
		return
	}
	if !f.readyAt.IsZero() && time.Since(f.readyAt) >= fwdStableAfter {
		f.fails = 0
	}
	f.fails++
	if f.fails >= fwdMaxFailures {
		return
	}
	backoff := fwdBackoff
	if s.backoff != nil {
		backoff = s.backoff
	}
	gen := f.gen
	f.retrying = true
	f.timer = time.AfterFunc(backoff(f.fails), func() { s.autoRestart(f, gen) })
}

func (s *fwdState) autoRestart(f *portForward, gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || f.gen != gen || !f.retrying || s.findLocked(f.id) != f {
		return
	}
	// A forward never heals onto another cluster by itself: when the context name now means another
	// server than the one it was started against, it waits for the user's Restart.
	if s.holdIfMovedLocked(f) {
		return
	}
	f.restarts++
	s.launchLocked(f)
}

// holdIfMovedLocked puts f in an error state that says its context now points at another cluster
// (or is no longer in the kubeconfig, or that the kubeconfig cannot be read), when it does, and
// reports whether it did (requires s.mu). The local port stays closed until the user restarts it or
// the name is known to point at its own server again.
func (s *fwdState) holdIfMovedLocked(f *portForward) bool {
	now, changed := s.b.ServerAt(f.spec.Context)
	if f.server == "" {
		f.server = now // started before the first reading of the kubeconfig
	}
	if now == f.server {
		return false
	}
	f.held, f.retrying, f.status = true, false, "error"
	switch now {
	case "":
		f.err = fmt.Sprintf("The kubeconfig could not be read, so Rubban does not know whether “%[1]s” still points at the cluster this forward was started on. It starts by itself once that is known. Restart to connect to wherever “%[1]s” points now.", f.spec.Context)
	case "gone":
		f.err = fmt.Sprintf("“%s” is no longer in the kubeconfig, so this forward was not restarted. It starts again by itself if the name comes back for the same cluster.", f.spec.Context)
	default:
		f.err = fmt.Sprintf("“%s” now points at another cluster than the one this forward was started on, so it was not restarted by itself. Restart to connect to that cluster.", f.spec.Context)
	}
	f.lastError = lastLine(f.err)
	go s.resumeWhenBack(f, changed)
	return true
}

// resumeWhenBack waits for the next change of the server behind a held forward's context name and
// starts the forward again when the name points at the server it was started on.
func (s *fwdState) resumeWhenBack(f *portForward, changed <-chan struct{}) {
	select {
	case <-changed:
	case <-s.quit:
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !f.held || s.findLocked(f.id) != f {
		return
	}
	if s.holdIfMovedLocked(f) {
		return // still elsewhere (or gone): held again, with the message for where it is now
	}
	f.held, f.fails = false, 0
	f.restarts++
	s.launchLocked(f)
}

// create handles POST /api/forwards.
func (s *fwdState) create(body map[string]any) (fwdView, error) {
	var spec Spec
	var err error
	if spec.Context, err = validate.Text(body["context"], "context"); err != nil {
		return fwdView{}, err
	}
	if spec.Namespace, err = validate.Namespace(body["namespace"], false); err != nil {
		return fwdView{}, err
	}
	if spec.Resource, err = validate.Resource(body["resource"]); err != nil {
		return fwdView{}, err
	}
	if spec.Name, err = validate.Name(body["name"], "name"); err != nil {
		return fwdView{}, err
	}
	local, err := validate.Integer(body["localPort"], "local port", 0, 65535, validate.Fallback(0))
	if err != nil {
		return fwdView{}, err
	}
	remote, err := validate.Integer(body["remotePort"], "remote port", 1, 65535, nil)
	if err != nil {
		return fwdView{}, err
	}
	spec.RemotePort = int(remote)
	f, err := s.start(spec, int(local), true)
	if err != nil {
		return fwdView{}, err
	}
	s.persist()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(f), nil
}

// stop handles DELETE /api/forwards/:id.
func (s *fwdState) stop(ctx context.Context, id string) error {
	s.mu.Lock()
	f := s.findLocked(id)
	if f == nil {
		s.mu.Unlock()
		return apierr.New("Port forward not found", 404)
	}
	f.status, f.retrying = "stopped", false
	f.gen++
	if f.timer != nil {
		f.timer.Stop()
	}
	child, done := f.child, f.done
	s.removeLocked(id)
	s.mu.Unlock()
	if child != nil {
		child.Kill()
	}
	s.closeConsoleOf(id)
	s.persist()
	// Answer after kubectl has released the local port, so a restart can reuse it.
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil
}

// restartNow handles POST /api/forwards/:id/restart: kubectl is started again at once and the failure
// count starts over.
func (s *fwdState) restartNow(ctx context.Context, id string) (fwdView, error) {
	s.mu.Lock()
	f := s.findLocked(id)
	if f == nil {
		s.mu.Unlock()
		return fwdView{}, apierr.New("Port forward not found", 404)
	}
	if f.restarting {
		// Another restart of this forward is already under way: it answers for both.
		view := s.viewLocked(f)
		s.mu.Unlock()
		return view, nil
	}
	f.restarting = true
	f.gen++ // the old child's callbacks no longer count
	f.retrying = false
	if f.timer != nil {
		f.timer.Stop()
	}
	child, done := f.child, f.done
	f.child = nil
	s.mu.Unlock()
	if child != nil {
		child.Kill()
		// Wait until kubectl released the local port.
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	f.restarting = false
	if s.closed || s.findLocked(id) != f {
		s.mu.Unlock()
		return fwdView{}, apierr.New("Port forward not found", 404)
	}
	f.fails = 0
	f.restarts++
	// The user's Restart connects to whatever the context name points at now.
	before := f.server
	f.server, _ = s.b.ServerAt(f.spec.Context)
	f.held = false
	s.launchLocked(f)
	view, moved := s.viewLocked(f), f.keep && f.server != before
	s.mu.Unlock()
	if moved {
		s.persist() // the next start of Rubban restores it on the cluster the user chose
	}
	return view, nil
}

// --- persistence ---------------------------------------------------------------------------

type fwdSaved struct {
	ID         string `json:"id"`
	Context    string `json:"context"`
	Namespace  string `json:"namespace"`
	Resource   string `json:"resource"`
	Name       string `json:"name"`
	LocalPort  int    `json:"localPort"`
	RemotePort int    `json:"remotePort"`
	Server     string `json:"server,omitempty"` // digest of the server it was started against (ServerAt)
}

func (s *fwdState) savePath() string { return filepath.Join(s.b.DataDir(), "forwards.json") }

// persist writes the user's forwards to forwards.json. Console forwards are not part of it. A write
// failure is logged, not reported: the forward itself works.
func (s *fwdState) persist() {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return // closing Rubban must not forget the forwards
	}
	saved := make([]fwdSaved, 0, len(s.list))
	for _, f := range s.list {
		if f.keep && f.status != "stopped" {
			saved = append(saved, fwdSaved{f.id, f.spec.Context, f.spec.Namespace, f.spec.Resource, f.spec.Name, f.localPort, f.spec.RemotePort, f.server})
		}
	}
	s.mu.Unlock()
	data, err := json.MarshalIndent(saved, "", "  ")
	if err == nil {
		if err = os.MkdirAll(s.b.DataDir(), 0o700); err == nil {
			err = procutil.WriteFileAtomic(s.savePath(), data, 0o600, 8)
		}
	}
	if err != nil {
		s.b.Logger().Warn("Could not save port forwards: "+err.Error(), nil)
	}
}

// restore starts the forwards saved by the last run, each on its saved local port. A port that is in
// use leaves the forward listed with an error so the user sees it and can replace it.
func (s *fwdState) restore() {
	data, err := os.ReadFile(s.savePath())
	if err != nil {
		return
	}
	var saved []fwdSaved
	if json.Unmarshal(data, &saved) != nil {
		return
	}
	// What each context points at now, read before taking the lock (it may run kubectl once).
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	servers := map[string]string{}
	for _, item := range saved {
		if _, ok := servers[item.Context]; !ok && item.Server != "" {
			servers[item.Context] = s.b.ServerNow(ctx, item.Context)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for _, item := range saved {
		spec := Spec{Context: item.Context, Namespace: item.Namespace, Resource: item.Resource, Name: item.Name, RemotePort: item.RemotePort}
		if validFwdSaved(item) != nil || s.findLocked(item.ID) != nil {
			continue
		}
		f := &portForward{id: item.ID, spec: spec, localPort: item.LocalPort, createdAt: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), keep: true, probe: true, server: item.Server}
		s.list = append(s.list, f)
		if item.Server != "" && servers[item.Context] != item.Server && s.holdIfMovedLocked(f) {
			continue // restored only onto the server it was started against
		}
		if f.server == "" {
			f.server, _ = s.b.ServerAt(spec.Context)
		}
		s.launchLocked(f)
		f.probe = false
	}
}

// validFwdSaved applies the API's validation to a saved forward: the file is the user's, but it is
// still input to kubectl.
func validFwdSaved(item fwdSaved) error {
	if _, err := validate.Text(item.Context, "context"); err != nil {
		return err
	}
	if _, err := validate.Namespace(item.Namespace, false); err != nil {
		return err
	}
	if _, err := validate.Resource(item.Resource); err != nil {
		return err
	}
	if _, err := validate.Name(item.Name, "name"); err != nil {
		return err
	}
	if _, err := validate.Integer(item.LocalPort, "local port", 0, 65535, nil); err != nil {
		return err
	}
	_, err := validate.Integer(item.RemotePort, "remote port", 1, 65535, nil)
	return err
}

func (s *fwdState) closeConsoleOf(forwardID string) {
	s.mu.Lock()
	var closing []*fwdConsole
	for key, c := range s.console {
		if c.forward.id == forwardID {
			delete(s.console, key)
			closing = append(closing, c)
		}
	}
	s.mu.Unlock()
	for _, c := range closing {
		c.embed.close()
	}
}

func (s *fwdState) statusOf(f *portForward) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return f.status
}

// ready returns a ready forward for the target: an existing live one, or a new kubectl started now.
func (s *fwdState) ready(ctx context.Context, spec Spec) (*portForward, error) {
	f, err := s.startOrReuse(spec, 0, false, true)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(25 * time.Second)
	for s.statusOf(f) == "starting" && time.Now().Before(deadline) && ctx.Err() == nil && !s.b.IsClosed() {
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	status, reason, child := f.status, f.err, f.child
	if status != "ready" && !f.keep {
		// Do not leave a failed console forward behind in Port Forwarding.
		f.status = "stopped"
		s.removeLocked(f.id)
	}
	s.mu.Unlock()
	if status != "ready" {
		if child != nil && !f.keep {
			child.Kill()
		}
		why := ""
		if reason != "" {
			why = ": " + strings.SplitN(reason, "\n", 2)[0]
		} else if status == "starting" {
			why = " within 25 seconds"
		}
		return nil, apierr.New(fmt.Sprintf("The port forward to %s/%s:%d did not start%s", spec.Resource, spec.Name, spec.RemotePort, why), 502)
	}
	return f, nil
}

// ConsoleSpec describes a console to open.
type ConsoleSpec struct {
	Spec
	Scheme      string
	Credentials func(ctx context.Context) (any, error)
	Login       *LoginForm // the console's own sign-in page; nil: Rubban does not sign in
	Path        string     // where the console starts, "" means "/"
	PageScript  string     // what the bridge does for one product's page: "" or "rabbitmq"
	ReadOnly    bool       // only GET and HEAD are passed on
	Paths       []string   // the path prefixes passed on, "/x$" for exactly /x; empty means all
}

// LoginForm tells the bridge how a console's own sign-in page works. Every field is a CSS selector
// except FailedText.
type LoginForm struct {
	User, Password, Submit string // Submit "" means the form's own submit button
	SignedIn               string // an element that exists only once signed in
	Failed, FailedText     string // the element that shows a refusal, and a regexp its text matches ("" = any text)
	Script                 bool   // the page's own script handles the form (RabbitMQ), not a form post
}

func (s *fwdState) consoleKey(spec Spec) string {
	return fmt.Sprintf("%q|%q|%q|%q|%d", spec.Context, spec.Namespace, spec.Resource, spec.Name, spec.RemotePort)
}

// target is asked by the proxy on every request: the live forward's port, or a restarted one. One
// restart serves every request that arrives while it is in progress.
func (s *fwdState) target(ctx context.Context, entry *fwdConsole, spec Spec) (int, error) {
	s.mu.Lock()
	if entry.forward.status == "ready" {
		port := entry.forward.localPort
		s.mu.Unlock()
		return port, nil
	}
	if entry.restarting == nil {
		restart := &fwdRestart{done: make(chan struct{})}
		entry.restarting = restart
		go func() {
			next, err := s.ready(context.Background(), spec)
			s.mu.Lock()
			if err == nil {
				if next != entry.forward && !entry.forward.keep {
					// The dead one leaves Port Forwarding, unless the user made it: that one restarts by itself.
					s.removeLocked(entry.forward.id)
				}
				entry.forward = next
				restart.port = next.localPort
			}
			restart.err = err
			entry.restarting = nil
			s.mu.Unlock()
			close(restart.done)
		}()
	}
	restart := entry.restarting
	s.mu.Unlock()
	select {
	case <-restart.done:
		return restart.port, restart.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type Opened struct {
	ForwardID string `json:"forwardId"`
	LocalPort int    `json:"localPort"`
	URL       string `json:"url"`
	Origin    string `json:"origin"`
}

// OpenEmbedded opens (or reuses) the console for one forwarded service: one console per
// [context, namespace, resource, name, remotePort].
func OpenEmbedded(b Backend, ctx context.Context, c ConsoleSpec) (Opened, error) {
	s := stateOf(b)
	key := s.consoleKey(c.Spec)
	s.mu.Lock()
	entry := s.console[key]
	s.mu.Unlock()
	if entry == nil {
		forward, err := s.ready(ctx, c.Spec)
		if err != nil {
			return Opened{}, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return Opened{}, apierr.New("Backend is closed", 503)
		}
		entry = s.console[key]
		if entry == nil {
			created := &fwdConsole{forward: forward}
			origins := []string{fmt.Sprintf("http://127.0.0.1:%d", b.Port()), fmt.Sprintf("http://localhost:%d", b.Port())}
			embed, err := newEmbedProxy(embedProxyOptions{
				target:        func(ctx context.Context) (int, error) { return s.target(ctx, created, c.Spec) },
				parentOrigins: origins,
				upstreamTLS:   c.Scheme == "https",
				credentials:   c.Credentials,
				log:           func(message string) { b.Logger().Warn(message, nil) },
			})
			if err != nil {
				s.mu.Unlock()
				return Opened{}, err
			}
			created.embed = embed
			s.console[key] = created
			entry = created
		}
		s.mu.Unlock()
	} else if _, err := s.target(ctx, entry, c.Spec); err != nil {
		return Opened{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	port := entry.embed.port
	return Opened{ForwardID: entry.forward.id, LocalPort: entry.forward.localPort, URL: fmt.Sprintf("http://127.0.0.1:%d/", port), Origin: fmt.Sprintf("http://127.0.0.1:%d", port)}, nil
}

func init() {
	server.RegisterHooks(server.Hooks{Start: func(b *server.Backend) { stateOf(b).restore() }})
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		switch {
		case q.Method == "GET" && q.Route == "/api/forwards":
			return kobj.Obj{"items": stateOf(b).views()}, 200, true, nil
		case q.Method == "POST" && q.Route == "/api/forwards":
			view, err := stateOf(b).create(q.Body)
			return view, 201, true, err
		case q.Method == "POST" && strings.HasPrefix(q.Route, "/api/forwards/") && strings.HasSuffix(q.Route, "/restart"):
			id := strings.TrimSuffix(strings.TrimPrefix(q.Route, "/api/forwards/"), "/restart")
			view, err := stateOf(b).restartNow(q.Ctx, id)
			return view, 200, true, err
		case q.Method == "DELETE" && strings.HasPrefix(q.Route, "/api/forwards/"):
			if err := stateOf(b).stop(q.Ctx, strings.TrimPrefix(q.Route, "/api/forwards/")); err != nil {
				return nil, 0, true, err
			}
			return kobj.Obj{"ok": true}, 200, true, nil
		}
		return nil, 0, false, nil
	})
}
