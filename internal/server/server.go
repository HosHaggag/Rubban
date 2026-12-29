// Package server is the Rubban backend: an HTTP and WebSocket API on 127.0.0.1 that drives kubectl and helm.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/logging"
	"github.com/HosHaggag/rubban/internal/version"
)

const bodyLimit = 2 * 1024 * 1024

// bodyDeadline bounds how long a request may take to send its body (a variable for the tests).
var bodyDeadline = 30 * time.Second

// Options configure a Backend.
type Options struct {
	DataDir     string
	KubectlPath string
	HelmPath    string
	// Runner replaces process spawning (tests). When set, kubectl and helm count as installed.
	Runner CommandRunner
	Logger *logging.Logger
	// UI is the file system served at /. Nil serves no UI.
	UI fs.FS
	// DesktopBridge is served at /desktop-bridge.js (empty in web mode).
	DesktopBridge []byte
	// Desktop enables the /api/desktop/* routes (desktop app only).
	Desktop DesktopHooks
	// MigratedFrom is the folder this run copied its settings from (installer builds, first run).
	MigratedFrom string
	// Smoke enables the smoke-test reporting routes.
	Smoke   bool
	Version string
	// DisableLive turns the live layer off, leaving one-shot kubectl only.
	DisableLive bool
	// ProxyStarter replaces `kubectl proxy` (tests). Setting it keeps the live layer on even with an
	// injected Runner, which otherwise disables it.
	ProxyStarter live.ProxyStarter
	// LiveConfig tunes the live layer's timings (tests). Its Starter field is ignored.
	LiveConfig live.Config
	// IdentityPoll is how often the kubeconfig files are checked for changes made outside Rubban
	// (default 3 seconds; tests shorten it).
	IdentityPoll time.Duration
}

// Connection describes a started backend.
type Connection struct {
	URL   string `json:"url"`
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// Backend serves the API.
type Backend struct {
	opts     Options
	dataDir  string
	token    string
	version  string
	tools    map[string]ToolInfo
	toolPath map[string]string
	runner   CommandRunner
	procs    processes
	logger   *logging.Logger
	kubecfgs *kubeconfigStore
	live     *live.Live // nil when the live layer is off
	auth     authBook

	identities   identityBook
	identityStop chan struct{}

	port     atomic.Int64
	closed   atomic.Bool
	closing  sync.Once // runs the Closing hooks before closed is set
	srv      *http.Server
	listener net.Listener

	runMu   sync.Mutex
	runs    map[int]context.CancelFunc
	nextRun int

	prefsMu   sync.RWMutex // held while preferences.json is read, changed and written
	uiStateMu sync.Mutex   // the same for ui-state.json
}

// New creates a Backend. Call Start to listen.
func New(opts Options) *Backend {
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "rubban")
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	tokenBytes := make([]byte, 32)
	_, _ = rand.Read(tokenBytes)
	b := &Backend{opts: opts, dataDir: dataDir, token: hex.EncodeToString(tokenBytes), logger: opts.Logger, runs: map[int]context.CancelFunc{}}
	b.version = opts.Version
	if b.version == "" {
		b.version = version.Version
	}
	b.tools = map[string]ToolInfo{}
	b.toolPath = map[string]string{}
	for _, name := range []string{"kubectl", "helm"} {
		p, info := resolveTool(opts, name)
		b.tools[name], b.toolPath[name] = info, p
	}
	b.runner = opts.Runner
	if b.runner == nil {
		b.runner = b.execRunner
	}
	b.kubecfgs = newKubeconfigStore(dataDir)
	b.identityStop = make(chan struct{})
	b.initLive()
	for _, h := range hooks {
		if h.New != nil {
			h.New(b)
		}
	}
	return b
}

// Hooks let a feature package take part in a Backend's life: New runs at the end of New, Start
// once the listener is up, Closing once at the start of Close while commands still run (it must
// return within a few seconds: quit waits for it), Close after Close has cancelled the tracked runs
// and killed the child processes. Features register them from init() with RegisterHooks.
type Hooks struct {
	New     func(b *Backend)
	Start   func(b *Backend)
	Closing func(b *Backend)
	Close   func(b *Backend)
	// Forget runs when the kubeconfig behind a context name changed (see kubeidentity.go): drop
	// everything kept for that name.
	Forget func(b *Backend, kubeContext string)
}

var hooks []Hooks

// RegisterHooks adds a feature's lifecycle hooks. Call it from init().
func RegisterHooks(h Hooks) { hooks = append(hooks, h) }

// StreamHandler serves one WebSocket path; the request is already authorised.
type StreamHandler func(b *Backend, w http.ResponseWriter, r *http.Request)

var streams = map[string]StreamHandler{}

// RegisterStream claims a WebSocket path (for example /api/logs) for a feature. Call it from init().
func RegisterStream(path string, h StreamHandler) { streams[path] = h }

// DataDir is the folder this Backend keeps its files in.
func (b *Backend) DataDir() string { return b.dataDir }

// Logger is the Backend's logger.
func (b *Backend) Logger() *logging.Logger { return b.logger }

// Port is the listening port, 0 before Start.
func (b *Backend) Port() int { return int(b.port.Load()) }

// RunnerInjected reports whether commands are answered by an injected Runner (tests), which
// cannot stream.
func (b *Backend) RunnerInjected() bool { return b.opts.Runner != nil }

// TrackProcess registers a child so Close can end it and returns the function that forgets it.
func (b *Backend) TrackProcess(proc *os.Process) func() { return b.procs.track(proc) }

// CredentialStatus is what the Backend currently believes about a context's credentials: "" when
// nothing is known, "ok" or "expired".
func (b *Backend) CredentialStatus(kubeContext string) string { return b.authOf(kubeContext).Status }

// ForgetTool makes a tool count as not installed (tests of the paths that need one).
func (b *Backend) ForgetTool(name string) { b.tools[name] = ToolInfo{} }

// IsClosed reports whether Close has run; long-lived handlers stop their loops when it does.
func (b *Backend) IsClosed() bool { return b.closed.Load() }

// TrackRun registers a cancel function that Close calls for a run still in flight. The returned
// function unregisters it; call it when the run ends.
func (b *Backend) TrackRun(cancel context.CancelFunc) func() {
	b.runMu.Lock()
	b.nextRun++
	id := b.nextRun
	b.runs[id] = cancel
	b.runMu.Unlock()
	return func() {
		b.runMu.Lock()
		delete(b.runs, id)
		b.runMu.Unlock()
	}
}

// KubeEnv is the environment for kubectl and helm: the user's kubeconfig plus imported ones.
// It returns nil (inherit) while nothing is imported.
func (b *Backend) KubeEnv() []string {
	variable := b.kubecfgs.variable()
	if variable == "" {
		return nil
	}
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "KUBECONFIG=") {
			env = append(env, kv)
		}
	}
	return append(env, "KUBECONFIG="+variable)
}

// Kube runs kubectl with args through Run.
func (b *Backend) Kube(ctx context.Context, args []string, opts RunOptions) (Result, error) {
	tool, err := b.RequireTool("kubectl")
	if err != nil {
		return Result{}, err
	}
	return b.Run(ctx, tool, args, opts)
}

// Helm runs helm with args through Run.
func (b *Backend) Helm(ctx context.Context, args []string, opts RunOptions) (Result, error) {
	tool, err := b.RequireTool("helm")
	if err != nil {
		return Result{}, err
	}
	return b.Run(ctx, tool, args, opts)
}

// HelmListArgs is `helm list` for every release in every state, as JSON. Helm 3 calls that
// --all, which Helm 4 removed; the six state flags select the same releases on both. --max=0 is no
// limit: without it Helm returns the first 256 by name and does not say that there are more.
func HelmListArgs(kubeContext string, nsArgs []string) []string {
	args := []string{"list", "--deployed", "--failed", "--pending", "--superseded", "--uninstalled", "--uninstalling", "--max=0", "--output=json", "--kube-context=" + kubeContext}
	return append(args, nsArgs...)
}

// HelmTime reads the "updated" of `helm list`: a time as Go prints it, in the zone the release was
// deployed from ("2026-12-28 17:59:51.075374633 +0300 +03"). The zero time is no time ("-").
func HelmTime(text string) time.Time {
	fields := strings.Fields(text)
	if len(fields) < 3 {
		return time.Time{}
	}
	// The zone's name adds nothing to its offset, and not every one can be parsed.
	t, _ := time.Parse("2006-01-02 15:04:05 -0700", strings.Join(fields[:3], " "))
	return t
}

// Start listens on 127.0.0.1:port (0 picks a free port).
func (b *Backend) Start(port int) (Connection, error) {
	if b.IsClosed() {
		return Connection{}, apierr.New("Backend is closed", 503)
	}
	if b.listener != nil {
		return b.connection(), nil
	}
	if port < 0 || port > 65535 {
		return Connection{}, apierr.Bad("Invalid port")
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return Connection{}, err
	}
	b.listener = ln
	b.port.Store(int64(ln.Addr().(*net.TCPAddr).Port))
	b.srv = &http.Server{
		Handler:           b,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    64 * 1024,
	}
	go func() { _ = b.srv.Serve(ln) }()
	go b.watchIdentities(b.identityStop, b.opts.IdentityPoll)
	go b.endLeftoverProxies()
	for _, h := range hooks {
		if h.Start != nil {
			h.Start(b)
		}
	}
	return b.connection(), nil
}

func (b *Backend) connection() Connection {
	p := int(b.port.Load())
	return Connection{URL: fmt.Sprintf("http://127.0.0.1:%d", p), Port: p, Token: b.token}
}

// Close stops the listener and every child process.
func (b *Backend) Close() error {
	b.closing.Do(func() {
		for _, h := range hooks {
			if h.Closing != nil {
				h.Closing(b)
			}
		}
	})
	if !b.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(b.identityStop)
	b.runMu.Lock()
	for _, cancel := range b.runs {
		cancel()
	}
	b.runMu.Unlock()
	b.live.Close()
	b.procs.killAll()
	for _, h := range hooks {
		if h.Close != nil {
			h.Close(b)
		}
	}
	if b.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := b.srv.Shutdown(ctx); err != nil {
			_ = b.srv.Close()
		}
	}
	return nil
}

// --- request handling ------------------------------------------------------------------

func (b *Backend) authorize(r *http.Request, websocket bool) error {
	port := b.port.Load()
	if port == 0 {
		return apierr.New("Invalid local Host header", 403)
	}
	host := r.Host
	if host != fmt.Sprintf("127.0.0.1:%d", port) && host != fmt.Sprintf("localhost:%d", port) {
		return apierr.New("Invalid local Host header", 403)
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if origin != fmt.Sprintf("http://127.0.0.1:%d", port) && origin != fmt.Sprintf("http://localhost:%d", port) {
			return apierr.New("Invalid local Origin", 403)
		}
	}
	// Requests a page of another site makes without an Origin header (a script or image tag, a
	// no-cors fetch) are refused too: nothing here is for other sites, not even the static files.
	if CrossSite(r) {
		return apierr.New("Cross-site request refused", 403)
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		var supplied string
		if websocket {
			supplied = r.URL.Query().Get("token")
		} else {
			supplied = r.Header.Get("X-Rubban-Token")
			if supplied == "" {
				if m := bearerRE.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
					supplied = m[1]
				}
			}
		}
		if !tokenRE.MatchString(supplied) || subtle.ConstantTimeCompare([]byte(supplied), []byte(b.token)) != 1 {
			return apierr.New("Unauthorized", 401)
		}
	}
	return nil
}

// CrossSite reports a request that a page of another site made from inside it: a script, image or
// stylesheet tag, a fetch, a form post. A plain navigation to the page (a link followed, an iframe) is
// not one; what a frame may show is up to frame-ancestors. Browsers that send no Sec-Fetch-Site
// headers are let through, and the Host, Origin and token checks still apply to them.
func CrossSite(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") != "cross-site" {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	navigation := (dest == "document" || dest == "iframe") && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	return !navigation
}

var (
	bearerRE = regexp.MustCompile(`^Bearer ([a-f0-9]{64})$`)
	tokenRE  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
}

func writeJSON(w http.ResponseWriter, v any, status int) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		buf.Reset()
		buf.WriteString(`{"error":"Unable to encode response"}`)
		status = 500
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bytes.TrimRight(buf.Bytes(), "\n"))
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// rejectUpgrade answers a refused WebSocket upgrade with a bare status line.
func rejectUpgrade(w http.ResponseWriter, status int) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(status)
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d Rejected\r\nConnection: close\r\nContent-Length: 0\r\n\r\n", status)
	_ = conn.Close()
}

// Request is the parsed view of an API call handed to route handlers.
// Request is one API call as the route handlers see it: the context, method and path, the parsed
// query and JSON body, and the underlying *http.Request for handlers that upgrade to a WebSocket.
// It is exported so that feature packages can register handlers through RegisterRoutes.
type Request struct {
	Ctx    context.Context
	Method string
	Route  string
	Query  map[string]string
	Body   map[string]any
	HTTP   *http.Request
}

// Q is the query parameter key, or nil when it is absent.
func (q *Request) Q(key string) any {
	if v, ok := q.Query[key]; ok {
		return v
	}
	return nil
}

func (b *Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w.Header())
	if isWebSocket(r) {
		b.serveWebSocket(w, r)
		return
	}
	ctx := r.Context()
	defer func() {
		if rec := recover(); rec != nil {
			err := fmt.Errorf("panic: %v", rec)
			b.logger.Error(err, map[string]any{"route": r.URL.Path})
			writeJSON(w, map[string]string{"error": "Internal error"}, 500)
		}
	}()
	if err := b.authorize(r, false); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()}, apierr.StatusOf(err))
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		if err := b.serveUI(w, r); err != nil {
			writeJSON(w, map[string]string{"error": err.Error()}, apierr.StatusOf(err))
		}
		return
	}
	var body map[string]any
	method := r.Method
	hasBody := method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch ||
		(method == http.MethodDelete && (r.ContentLength > 0 || len(r.TransferEncoding) > 0))
	if hasBody {
		// Only the upload is timed. A deadline left on the connection also ends the wait for the
		// cluster: the server watches the connection while the handler runs, and a deadline that
		// passes there cancels the request.
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(bodyDeadline))
		var err error
		if body, err = readJSONBody(r); err != nil {
			// The deadline stays on: net/http still waits for the rest of the body before it answers.
			writeJSON(w, map[string]string{"error": apierr.ShortError(err)}, apierr.StatusOf(err))
			return
		}
		_ = rc.SetReadDeadline(time.Time{})
	}
	if body == nil {
		body = map[string]any{}
	}
	query := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			query[k] = v[len(v)-1]
		}
	}
	req := &Request{Ctx: ctx, Method: method, Route: r.URL.Path, Query: query, Body: body, HTTP: r}
	result, status, err := b.dispatch(req)
	if ctx.Err() != nil {
		// The page went away, so usually nobody reads this. Returning without an answer would send
		// an empty 200, which a page that is still there takes for an empty list.
		writeJSON(w, map[string]string{"error": "The request was cancelled before the cluster answered."}, http.StatusGatewayTimeout)
		return
	}
	if err != nil {
		if apierr.StatusOf(err) >= 500 {
			b.logger.Error(err, map[string]any{"route": r.URL.Path})
		}
		err = b.TagCredentials(err, requestContext(req))
		writeJSON(w, errorBody(err), apierr.StatusOf(err))
		return
	}
	writeJSON(w, result, status)
}

// requestContext is the kubeconfig context a request is about, when it names one.
func requestContext(q *Request) string {
	if v := q.Query["context"]; v != "" {
		return v
	}
	v, _ := q.Body["context"].(string)
	return v
}

// errorBody is the JSON answer for a failed request; credential failures carry their code.
func errorBody(err error) map[string]string {
	body := map[string]string{"error": apierr.ShortError(err)}
	var p *apierr.Problem
	if errors.As(err, &p) && p.Code != "" {
		body["code"] = p.Code
		if p.Plugin != "" {
			body["plugin"] = p.Plugin
		}
		if p.Context != "" {
			body["context"] = p.Context
		}
	}
	return body
}

func readJSONBody(r *http.Request) (map[string]any, error) {
	if r.ContentLength > bodyLimit {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, bodyLimit))
		return nil, apierr.New("Request body is too large", 413)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, bodyLimit+1))
	if err != nil {
		return nil, apierr.New("Request aborted", 400)
	}
	if len(data) > bodyLimit {
		return nil, apierr.New("Request body is too large", 413)
	}
	if len(data) == 0 {
		return map[string]any{}, nil
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
	if ct != "application/json" && !jsonTypeRE.MatchString(ct) {
		return nil, apierr.New("Use application/json for request bodies", 415)
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&out); err != nil || out == nil || dec.More() {
		return nil, apierr.Bad("Invalid JSON object")
	}
	return out, nil
}

var jsonTypeRE = regexp.MustCompile(`^application/[\w.+-]+\+json$`)

var contentTypes = map[string]string{
	".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml",
	".png": "image/png", ".ico": "image/x-icon", ".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf",
}

func (b *Backend) csp() string {
	p := b.port.Load()
	return fmt.Sprintf("default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self' ws://127.0.0.1:%d ws://localhost:%d; frame-src http://127.0.0.1:* http://localhost:*; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'", p, p)
}

func (b *Backend) serveUI(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return apierr.New("Method not allowed", 405)
	}
	name := r.URL.Path
	if strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return apierr.Bad("Invalid request path")
	}
	var contents []byte
	ext := strings.ToLower(path.Ext(name))
	if name == "/" {
		ext = ".html"
	}
	switch {
	case name == "/desktop-bridge.js":
		contents, ext = b.opts.DesktopBridge, ".js"
	case b.opts.UI == nil:
		return apierr.New("File not found", 404)
	default:
		file := "index.html"
		if name != "/" {
			file = strings.TrimPrefix(path.Clean(name), "/")
		}
		if _, ok := contentTypes[ext]; !ok || !fs.ValidPath(file) {
			return apierr.New("File not found", 404)
		}
		data, err := fs.ReadFile(b.opts.UI, file)
		if err != nil || len(data) > 15*1024*1024 {
			return apierr.New("File not found", 404)
		}
		contents = data
	}
	if _, ok := contentTypes[ext]; !ok {
		return apierr.New("File not found", 404)
	}
	w.Header().Set("Content-Security-Policy", b.csp())
	if ext == ".html" {
		contents = bytes.ReplaceAll(contents, []byte("__RUBBAN_TOKEN__"), []byte(b.token))
	}
	w.Header().Set("Content-Type", contentTypes[ext]+"; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(contents)))
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = w.Write(contents)
	}
	return nil
}

func (b *Backend) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	if err := b.authorize(r, true); err != nil {
		rejectUpgrade(w, apierr.StatusOf(err))
		return
	}
	switch r.URL.Path {
	case "/api/watch":
		b.serveWatch(w, r)
	case "/api/desktop/events":
		if b.opts.Desktop == nil {
			rejectUpgrade(w, 404)
			return
		}
		b.serveDesktopEvents(w, r)
	default:
		h, ok := streams[r.URL.Path]
		if !ok {
			rejectUpgrade(w, 404)
			return
		}
		h(b, w, r)
	}
}
