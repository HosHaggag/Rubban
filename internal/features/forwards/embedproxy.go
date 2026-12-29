package forwards

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	_ "embed" // bridge.js
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A loopback reverse proxy in front of a port forward, so a web console (the RabbitMQ management
// UI) can be shown inside Rubban:
//   - it runs on its own port, so the console is a different origin from Rubban and cannot reach
//     Rubban's API token or DOM;
//   - every response asks for an origin-keyed agent cluster (Origin-Agent-Cluster: ?1), so the web
//     view runs the console in a process of its own. Chromium otherwise keeps it in Rubban's
//     process, since ports do not count towards a site, and the RabbitMQ console signs in and
//     starts with synchronous requests through the tunnel: each one froze all of Rubban until the
//     cluster answered, and for good when a stream stalled. The console stays same-site with
//     Rubban (127.0.0.1), where the session cookie it sets without SameSite keeps working;
//     another host would make it a third-party frame, and that cookie is refused there;
//   - only Rubban's window may frame it (frame-ancestors), and X-Frame-Options is dropped;
//   - no other page may use it: every console is on 127.0.0.1, one site for the browser, so what a
//     page of another console sends is refused like what a page of another site sends;
//   - its cookies are its own: 127.0.0.1 has one cookie jar for all ports, so each console's cookies
//     carry its port in their name there, and it is sent no others. This keeps consoles out of each
//     other's way and is no wall: the scripts of a hostile page reach the whole jar (bridge.js
//     shadows document.cookie, not the accessor behind it), and a request to any other port of
//     127.0.0.1 that leads to its server, a plain port forward for one, takes the whole jar along;
//   - a console without a sign-in passes on only what the catalog says is safe (ReadOnly, Paths);
//   - a small bridge script (bridge.js) runs in the console's page before the page's own scripts. When
//     the console shows its sign-in form it asks the proxy for the login, with a token only that
//     page is given, and fills the form, so credentials never appear in an address;
//   - request paths are forwarded byte for byte (RabbitMQ encodes the default vhost as %2F);
//   - the Host header must name this proxy, which blocks DNS-rebinding pages.
//
// All of this holds on the proxy's port only. The tunnel behind it is a kubectl port-forward with a
// port of its own on 127.0.0.1, which checks nothing: whoever finds it goes past every rule above.

const embedBridgePath = "/__rubban/bridge.js"

// embedBridgeSource is a function; the proxy serves it called with this console's settings.
//
//go:embed bridge.js
var embedBridgeSource string

func embedJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimRight(buf.String(), "\n")
}

// embedBridge is the bridge script for the console on this port. Its login field is null for a
// console Rubban does not sign in to.
func embedBridge(opts embedProxyOptions, loginToken string, port int) string {
	settings := map[string]any{"parents": append([]string{}, opts.parentOrigins...), "token": loginToken, "cookies": embedCookiePrefix(port), "login": nil, "pageScript": opts.pageScript}
	if l := opts.login; l != nil {
		settings["login"] = map[string]any{"user": l.User, "password": l.Password, "submit": l.Submit, "signedIn": l.SignedIn, "failed": l.Failed, "failedText": l.FailedText, "script": l.Script}
	}
	return strings.TrimRight(embedBridgeSource, "\n") + "(" + embedJSON(settings) + ");\n"
}

var embedHopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// embedFrameHeaders replaces any frame-ancestors directive with one that admits only the Rubban window.
func embedFrameHeaders(headers http.Header, parentOrigins []string) http.Header {
	result := headers.Clone()
	if result == nil {
		result = http.Header{}
	}
	result.Del("X-Frame-Options")
	var policies []string
	for _, value := range result.Values("Content-Security-Policy") {
		var kept []string
		for _, part := range strings.Split(value, ";") {
			part = strings.TrimSpace(part)
			if part != "" && !embedFrameAncestorsRE.MatchString(part) {
				kept = append(kept, part)
			}
		}
		policies = append(policies, strings.Join(kept, "; "))
	}
	if len(policies) == 0 {
		policies = []string{""}
	}
	result.Del("Content-Security-Policy")
	for _, policy := range policies {
		if policy != "" {
			policy += "; "
		}
		result.Add("Content-Security-Policy", policy+"frame-ancestors "+strings.Join(parentOrigins, " "))
	}
	return result
}

var (
	embedFrameAncestorsRE = regexp.MustCompile(`(?i)^frame-ancestors\b`)
	embedPageStartREs     = []*regexp.Regexp{regexp.MustCompile(`(?i)<head(\s[^>]*)?>`), regexp.MustCompile(`(?i)<html(\s[^>]*)?>`), regexp.MustCompile(`(?i)<!doctype[^>]*>`)}
	embedHTMLTypeRE       = regexp.MustCompile(`(?i)^text/html`)
	embedTokenRE          = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// embedCookiePrefix is put in front of the name of every cookie of the console on this port.
func embedCookiePrefix(port int) string { return fmt.Sprintf("rbn%d_", port) }

// embedRequestCookies leaves only this console's cookies in a request, under the names the console
// gave them.
func embedRequestCookies(header http.Header, prefix string) {
	var kept []string
	for _, line := range header.Values("Cookie") {
		for _, pair := range strings.Split(line, ";") {
			if own, ok := strings.CutPrefix(strings.TrimSpace(pair), prefix); ok {
				kept = append(kept, own)
			}
		}
	}
	header.Del("Cookie")
	if len(kept) > 0 {
		header.Set("Cookie", strings.Join(kept, "; "))
	}
}

// embedResponseCookies renames the cookies a console sets and drops what does not hold in front of
// it: its domain, and what needs HTTPS (the browser talks to the proxy over loopback HTTP).
func embedResponseCookies(header http.Header, prefix string) {
	values := header.Values("Set-Cookie")
	header.Del("Set-Cookie")
	for _, value := range values {
		parts := strings.Split(value, ";")
		kept := []string{prefix + strings.TrimSpace(parts[0])}
		for _, attribute := range parts[1:] {
			attribute = strings.TrimSpace(attribute)
			name, val, _ := strings.Cut(strings.ToLower(attribute), "=")
			switch strings.TrimSpace(name) {
			case "domain", "secure", "partitioned":
				continue
			case "samesite":
				if strings.TrimSpace(val) == "none" { // refused without Secure
					attribute = "SameSite=Lax"
				}
			}
			kept = append(kept, attribute)
		}
		header.Add("Set-Cookie", strings.Join(kept, "; "))
	}
}

// embedForeign reports a request that some other page makes to the console: of another site, or of
// another console, which is on the same site (127.0.0.1) with another port. Loading the console into
// a frame is not one: Rubban's window does that, and frame-ancestors admits only that window.
// Browsers that send no Sec-Fetch-Site are let through, as in server.CrossSite.
func embedForeign(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "cross-site" && site != "same-site" {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	return r.Method != http.MethodGet || (dest != "document" && dest != "iframe")
}

// embedRefusal says why a console's rules do not let a request through, "" when they do. The path is
// compared as the console will read it, and one that only leads to an allowed place through "..",
// an empty segment or a backslash is refused.
func embedRefusal(r *http.Request, readOnly bool, paths []string) string {
	if readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "Rubban shows this console for reading only and does not pass on a " + r.Method + "."
	}
	if len(paths) == 0 {
		return ""
	}
	at := r.URL.Path
	tidy := at == "/" || (path.Clean(at) == strings.TrimSuffix(at, "/") && !strings.Contains(at, `\`))
	for _, allowed := range paths {
		exact, whole := strings.CutSuffix(allowed, "$")
		if tidy && (at == exact || !whole && strings.HasPrefix(at, allowed)) {
			return ""
		}
	}
	return "Rubban does not open this part of the console: " + at
}

// embedInjectBridge puts the bridge in front of every script of the page: it has to be there before
// the first of them reads a cookie.
func embedInjectBridge(page []byte) []byte {
	at := 0
	for _, start := range embedPageStartREs {
		if loc := start.FindIndex(page); loc != nil {
			at = loc[1]
			break
		}
	}
	tag := `<script src="` + embedBridgePath + `"></script>`
	return slices.Concat(page[:at], []byte(tag), page[at:])
}

// embedIsPage reports whether the browser loads the response as a page of its own (as far as it says
// so), and not as something a page's script asked for: a piece of HTML gets no bridge.
func embedIsPage(r *http.Request) bool {
	dest := r.Header.Get("Sec-Fetch-Dest")
	return dest == "" || dest == "document" || dest == "iframe"
}

type embedProxyOptions struct {
	// target returns the upstream port. It is asked on every request: the console's port forward can
	// die and be restarted underneath the proxy, whose own port (the iframe's origin) never changes.
	target        func(ctx context.Context) (int, error)
	targetPort    int // used when target is nil
	parentOrigins []string
	upstreamTLS   bool
	maxHTMLBytes  int
	// responseTimeout bounds the wait for the console's response headers (default 30 s). A stream
	// of the port forward can stall without closing; a request on it would otherwise wait forever.
	responseTimeout time.Duration
	// probeTimeout bounds the question whether the console answers at all (default 4 s), and slow is
	// how long a request may go without an answer before that is asked (default 4 s).
	probeTimeout time.Duration
	slow         time.Duration
	// credentials, when set, enables /__rubban/login for the page's bridge; login is the form the
	// bridge fills with them, and pageScript what else it does there (ConsoleSpec).
	credentials func(ctx context.Context) (any, error)
	login       *LoginForm
	pageScript  string
	// readOnly and paths bound what is passed on (ConsoleSpec).
	readOnly bool
	paths    []string
	// listen opens the proxy's own port on 127.0.0.1 (default: any free one).
	listen func() (net.Listener, error)
	// stalled is told the local port of a tunnel that takes requests and answers none.
	stalled func(port int)
	// name is what the page that stands in for the console says it waits for.
	name string
	// log receives one line per failed request.
	log func(message string)
}

type embedProxy struct {
	opts       embedProxyOptions
	port       int
	loginToken string
	srv        *http.Server
	transport  *http.Transport
	lostAt     atomic.Int64 // when the tunnel last failed a request (Unix milliseconds), 0 for never

	askMu  sync.Mutex
	asking map[int]*tunnelQuestion

	loadsMu sync.Mutex
	loaded  string // the address the console's page was last loaded at, and when, for its loops
	loads   []time.Time
}

func newEmbedProxy(opts embedProxyOptions) (*embedProxy, error) {
	if opts.target == nil {
		fixed := opts.targetPort
		opts.target = func(context.Context) (int, error) { return fixed, nil }
	}
	if opts.maxHTMLBytes <= 0 {
		opts.maxHTMLBytes = 2 * 1024 * 1024
	}
	if opts.responseTimeout <= 0 {
		opts.responseTimeout = 30 * time.Second
	}
	if opts.probeTimeout <= 0 {
		opts.probeTimeout = 4 * time.Second
	}
	if opts.slow <= 0 {
		opts.slow = 4 * time.Second
	}
	p := &embedProxy{opts: opts}
	if opts.credentials != nil {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		p.loginToken = hex.EncodeToString(raw)
	}
	// Connections to the tunnel are kept alive: every new one is a new stream in kubectl's port
	// forward, and creating streams is what times out when the API server connection is flaky.
	// A stream can also stall without closing, so the wait for response headers is bounded; the
	// timeout closes that connection and forward retries a GET once on a fresh one.
	// An HTTPS console's certificate names the cluster service, not 127.0.0.1, so it is not verified.
	p.transport = &http.Transport{
		MaxConnsPerHost:       6,
		MaxIdleConnsPerHost:   6,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: opts.responseTimeout,
		DisableCompression:    true,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
	}
	if opts.upstreamTLS {
		p.transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} // #nosec G402 -- the tunnel ends at 127.0.0.1; the console certificate names the cluster service
	}
	if opts.listen == nil {
		opts.listen = func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	}
	ln, err := opts.listen()
	if err != nil {
		return nil, err
	}
	p.port = ln.Addr().(*net.TCPAddr).Port
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 15 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

func (p *embedProxy) close() {
	p.transport.CloseIdleConnections()
	_ = p.srv.Close()
	p.transport.CloseIdleConnections()
}

// embedWriter remembers whether the response has started, so a failure after that point can only
// abort the connection. It also gives every response, whichever path writes it, the header that
// keeps the console in a process of its own: the browser fixes an origin's agent cluster the
// first time a document from it loads, so no response from this origin may go without it.
type embedWriter struct {
	http.ResponseWriter
	started bool
}

func (w *embedWriter) WriteHeader(status int) {
	if !w.started {
		w.ResponseWriter.Header().Set("Origin-Agent-Cluster", "?1")
	}
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *embedWriter) Write(data []byte) (int, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (w *embedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (p *embedProxy) serve(rw http.ResponseWriter, r *http.Request) {
	w := &embedWriter{ResponseWriter: rw}
	host := strings.ToLower(r.Host)
	if host != fmt.Sprintf("127.0.0.1:%d", p.port) && host != fmt.Sprintf("localhost:%d", p.port) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(403)
		_, _ = w.Write([]byte("Invalid Host header"))
		return
	}
	// Another page may not use the console through this proxy: not by including the bridge script (it
	// carries the login token), not by sending requests to the console's API.
	if embedForeign(r) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(403)
		_, _ = w.Write([]byte("Request from another site refused"))
		return
	}
	switch r.RequestURI {
	case "/__rubban/login":
		p.serveLogin(w, r)
		return
	case "/__rubban/alive":
		p.serveAlive(w, r)
		return
	case embedBridgePath:
		body := embedBridge(p.opts, p.loginToken, p.port)
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(200)
		_, _ = w.Write([]byte(body))
		return
	}
	if why := embedRefusal(r, p.opts.readOnly, p.opts.paths); why != "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(403)
		_, _ = w.Write([]byte(why))
		return
	}
	p.forward(w, r)
}

func (p *embedProxy) serveLogin(w *embedWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json")
	supplied := r.Header.Get("X-Rubban-Embed-Token")
	if r.Method != http.MethodGet || p.loginToken == "" || !embedTokenRE.MatchString(supplied) || subtle.ConstantTimeCompare([]byte(supplied), []byte(p.loginToken)) != 1 {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != fmt.Sprintf("http://127.0.0.1:%d", p.port) && origin != fmt.Sprintf("http://localhost:%d", p.port) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"Invalid origin"}`))
		return
	}
	value, err := p.opts.credentials(r.Context())
	if err != nil {
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`{"error":"The Kubernetes Secret could not be read"}`))
		return
	}
	_, _ = w.Write([]byte(embedJSON(value)))
}

// serveAlive says whether the console answers through the tunnel now (200, else 503) and how many
// milliseconds ago a request last did not get through (-1: never). A page cannot tell a refused
// login from one that never arrived; the bridge asks here before it says "refused".
func (p *embedProxy) serveAlive(w *embedWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	port, err := p.opts.target(r.Context())
	if err == nil {
		err = p.probe(r.Context(), port)
	}
	lost := int64(-1)
	if at := p.lostAt.Load(); at != 0 {
		lost = time.Now().UnixMilli() - at
	}
	if err != nil {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_, _ = w.Write([]byte(embedJSON(map[string]any{"ok": err == nil, "lost": lost})))
}

// probe asks the console for anything at all on a connection of its own. Every answer counts.
func (p *embedProxy) probe(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, p.opts.probeTimeout)
	defer cancel()
	scheme := "http"
	if p.opts.upstreamTLS {
		scheme = "https"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fmt.Sprintf("%s://127.0.0.1:%d/", scheme, port), nil)
	if err != nil {
		return err
	}
	req.Host = fmt.Sprintf("127.0.0.1:%d", p.port)
	req.Close = true
	res, err := p.transport.RoundTrip(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// fail answers a request the tunnel did not answer: 503, which a page takes for "try again" (the
// RabbitMQ console goes on asking after a 503 and never again after a 502). Where the browser loads a
// page it gets one of Rubban's own, which loads the console as soon as it answers.
func (p *embedProxy) fail(w *embedWriter, r *http.Request, err error) {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	reason := err.Error()
	if !strings.HasPrefix(reason, "The port forward ") { // one that did not start says so itself
		reason = "The port forward is not answering: " + reason
	}
	var moved consoleMoved
	if errors.As(err, &moved) {
		reason = moved.text
	}
	if r.Context().Err() == nil { // else the page went away: nothing failed
		p.lostAt.Store(time.Now().UnixMilli())
		if p.opts.log != nil {
			// Without the query: a console may put anything there.
			p.opts.log(fmt.Sprintf("Console request %s %s failed: %s", r.Method, r.URL.EscapedPath(), err.Error()))
		}
	}
	if w.started {
		panic(http.ErrAbortHandler)
	}
	if embedLoadsPage(r) {
		p.serveWaiting(w, r, reason)
		return
	}
	w.Header().Set("Retry-After", "2")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(reason))
}

// embedLoadsPage reports whether the browser is loading a page, so that a page can be the answer.
// Where it does not say, what it accepts tells.
func embedLoadsPage(r *http.Request) bool {
	if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" {
		return dest == "document" || dest == "iframe"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// embedWaitingPage stands in for the console's page while the console does not answer. The bridge in
// it asks for the console every two seconds and loads the same address again when it is back. It is
// not one of Rubban's pages, so its colours are the system's, light or dark.
const embedWaitingPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Waiting for @NAME@</title>
<script src="` + embedBridgePath + `" data-waiting="@AGAIN@"></script>
<style>:root{color-scheme:light dark}body{font:13px/1.5 system-ui,sans-serif;margin:24px;max-width:720px;background:Canvas;color:CanvasText}p{margin:0 0 6px}</style></head>
<body><p><b>Waiting for @NAME@…</b></p><p>@REASON@</p></body></html>
`

func (p *embedProxy) serveWaiting(w *embedWriter, r *http.Request, reason string) {
	name := p.opts.name
	if name == "" {
		name = "the console"
	}
	// A posted form is not posted again: its address is loaded instead.
	again := "reload"
	if r.Method != http.MethodGet {
		again = "load"
	}
	page := strings.NewReplacer("@NAME@", html.EscapeString(name), "@AGAIN@", again, "@REASON@", html.EscapeString(reason)).Replace(embedWaitingPage)
	h := w.Header()
	h.Set("Retry-After", "2")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; frame-ancestors "+strings.Join(p.opts.parentOrigins, " "))
	h.Set("Content-Length", strconv.Itoa(len(page)))
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(page))
	}
}

const (
	embedLoadLimit = 6
	embedLoadTime  = 10 * time.Second
)

// loop reports whether the console's page keeps loading itself again (RabbitMQ's does while its
// version check gets an error): one address more than embedLoadLimit times in embedLoadTime.
func (p *embedProxy) loop(address string) bool {
	p.loadsMu.Lock()
	defer p.loadsMu.Unlock()
	now := time.Now()
	if address != p.loaded {
		p.loaded, p.loads = address, nil
	}
	p.loads = slices.DeleteFunc(p.loads, func(at time.Time) bool { return now.Sub(at) > embedLoadTime })
	if len(p.loads) >= embedLoadLimit {
		return true
	}
	p.loads = append(p.loads, now)
	return false
}

// forward sends the request upstream with its path untouched. A request without a body is sent once
// more, over a fresh connection to whatever target names by then, when nothing answered at all: a
// kept-alive socket the console closed just now, or a forward that died. When the answer is slow or the
// request is cut off, the console is asked for anything at all: a tunnel that answers nothing is
// replaced, and the request goes through the new one. kubectl cuts a request off itself after 30
// seconds on such a tunnel and goes on running, so neither its exit nor a timeout here would tell.
func (p *embedProxy) forward(w *embedWriter, r *http.Request) {
	idempotent := r.Method == http.MethodGet || r.Method == http.MethodHead
	if !strings.HasPrefix(r.RequestURI, "/") {
		w.WriteHeader(400)
		return
	}
	pathPart, query, hasQuery := strings.Cut(r.RequestURI, "?")
	if r.Method == http.MethodGet && embedLoadsPage(r) && p.loop(r.RequestURI) {
		p.serveWaiting(w, r, "The console keeps loading its page again. Rubban slows it down.")
		return
	}
	header := r.Header.Clone()
	for _, name := range embedHopHeaders {
		header.Del(name)
	}
	header.Set("Accept-Encoding", "identity")
	embedRequestCookies(header, embedCookiePrefix(p.port))
	scheme := "http"
	if p.opts.upstreamTLS {
		scheme = "https"
	}
	for attempt := 0; ; attempt++ {
		port, err := p.opts.target(r.Context())
		if err != nil {
			p.fail(w, r, err)
			return
		}
		out := &http.Request{
			Method: r.Method,
			URL:    &url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Opaque: pathPart, RawQuery: query, ForceQuery: hasQuery && query == ""},
			Host:   r.Host,
			Header: header,
			Proto:  "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		}
		attemptCtx, giveUp := context.WithCancel(r.Context())
		out = out.WithContext(attemptCtx)
		if idempotent {
			out.Body = http.NoBody
		} else {
			out.Body = r.Body
			out.ContentLength = r.ContentLength
		}
		var answered atomic.Bool
		watch := time.AfterFunc(p.opts.slow, func() {
			if p.dead(port) && !answered.Load() {
				giveUp()
			}
		})
		resp, err := p.transport.RoundTrip(out)
		answered.Store(true)
		watch.Stop()
		if err == nil {
			p.respond(w, r, resp)
			giveUp()
			return
		}
		given := attemptCtx.Err() != nil && r.Context().Err() == nil
		giveUp()
		ctx := r.Context()
		if given {
			err = errors.New("the tunnel took the request and gave no answer")
		} else if ctx.Err() == nil && !dialFailed(err) {
			p.dead(port)
		}
		if !idempotent || attempt > 0 || ctx.Err() != nil {
			p.fail(w, r, err)
			return
		}
		if dialFailed(err) {
			// Nobody listens there any more: the news that kubectl ended is a moment behind.
			select {
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
			}
		}
	}
}

func dialFailed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// dead asks whether the tunnel on port answers at all and has it replaced when it does not. The
// requests of a page that hang together share one question.
func (p *embedProxy) dead(port int) bool {
	if p.opts.stalled == nil {
		return false
	}
	p.askMu.Lock()
	q := p.asking[port]
	if q == nil {
		q = &tunnelQuestion{done: make(chan struct{})}
		if p.asking == nil {
			p.asking = map[int]*tunnelQuestion{}
		}
		p.asking[port] = q
		p.askMu.Unlock()
		if err := p.probe(context.Background(), port); err != nil && !dialFailed(err) {
			q.dead = true
			p.opts.stalled(port)
		}
		p.askMu.Lock()
		delete(p.asking, port)
		p.askMu.Unlock()
		close(q.done)
		return q.dead
	}
	p.askMu.Unlock()
	<-q.done
	return q.dead
}

type tunnelQuestion struct {
	done chan struct{}
	dead bool
}

func (p *embedProxy) respond(w *embedWriter, r *http.Request, resp *http.Response) {
	defer resp.Body.Close()
	out := embedFrameHeaders(resp.Header, p.opts.parentOrigins)
	embedResponseCookies(out, embedCookiePrefix(p.port))
	for _, name := range embedHopHeaders {
		out.Del(name)
	}
	dst := w.Header()
	for k, v := range out {
		dst[k] = v
	}
	if !embedHTMLTypeRE.MatchString(resp.Header.Get("Content-Type")) || !embedIsPage(r) || r.Method == http.MethodHead || resp.StatusCode == http.StatusNotModified {
		w.WriteHeader(resp.StatusCode)
		p.stream(w, resp.Body)
		return
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, int64(p.opts.maxHTMLBytes)+1))
	if err != nil {
		p.fail(w, r, err)
		return
	}
	if len(page) > p.opts.maxHTMLBytes {
		for k := range dst {
			delete(dst, k)
		}
		dst.Set("Content-Type", "text/plain")
		w.WriteHeader(502)
		_, _ = w.Write([]byte("Console page is too large to embed"))
		return
	}
	body := embedInjectBridge(page)
	dst.Del("Content-Length")
	dst.Del("Etag")
	dst.Set("Content-Length", strconv.Itoa(len(body)))
	dst.Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

// stream copies a body through, flushing as it goes so long-lived responses keep flowing.
func (p *embedProxy) stream(w *embedWriter, body io.Reader) {
	rc := http.NewResponseController(w)
	buf := make([]byte, 32*1024)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
}
