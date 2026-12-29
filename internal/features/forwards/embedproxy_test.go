package forwards

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// embedTestGet fetches with the stock client; the proxy is under test, not the client.
func embedTestGet(t *testing.T, target string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("GET", target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

// embedPortOf is the port of a URL such as http://127.0.0.1:4567.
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

func embedTestProxy(t *testing.T, opts embedProxyOptions) (*embedProxy, string) {
	t.Helper()
	p, err := newEmbedProxy(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p, fmt.Sprintf("http://127.0.0.1:%d", p.port)
}

// embedTokenOf reads the login token out of a console's bridge script, as its page could.
func embedTokenOf(t *testing.T, base string) string {
	t.Helper()
	_, script := embedTestGet(t, base+embedBridgePath, nil)
	m := regexp.MustCompile(`"token":"([a-f0-9]{64})"`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("no login token in the bridge")
	}
	return m[1]
}

func TestEmbedBridgeIsCalledWithTheConsolesSettings(t *testing.T) {
	script := embedBridge(embedProxyOptions{}, "", 4567)
	if !strings.HasSuffix(script, `})({"cookies":"rbn4567_","login":null,"pageScript":"","parents":[],"token":""});`+"\n") {
		t.Fatalf("a console without a sign-in: %s", script[len(script)-200:])
	}
	login := &LoginForm{User: "#u", Password: `input[name="p"]`, Submit: "#go", SignedIn: "#out", Failed: ".error", FailedText: "no|bad", Script: true}
	script = embedBridge(embedProxyOptions{parentOrigins: []string{"http://a", "http://b"}, login: login, pageScript: "rabbitmq"}, "t0", 1)
	want := `{"cookies":"rbn1_","login":{"failed":".error","failedText":"no|bad","password":"input[name=\"p\"]","script":true,"signedIn":"#out","submit":"#go","user":"#u"},"pageScript":"rabbitmq","parents":["http://a","http://b"],"token":"t0"}`
	if !strings.HasSuffix(script, "})("+want+");\n") {
		t.Fatalf("settings: %s", script[len(script)-300:])
	}
}

func TestEmbedFrameHeadersAndInjection(t *testing.T) {
	got := embedFrameHeaders(http.Header{"X-Frame-Options": {"DENY"}, "Content-Security-Policy": {"script-src 'self'; frame-ancestors 'none'"}}, []string{"http://127.0.0.1:1"})
	want := http.Header{"Content-Security-Policy": {"script-src 'self'; frame-ancestors http://127.0.0.1:1"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frame headers %v", got)
	}
	if got := embedFrameHeaders(http.Header{}, []string{"a", "b"}); !reflect.DeepEqual(got, http.Header{"Content-Security-Policy": {"frame-ancestors a b"}}) {
		t.Fatalf("no csp: %v", got)
	}
	tag := `<script src="/__rubban/bridge.js"></script>`
	// The bridge comes before every script of the page, and never in front of the doctype.
	for in, want := range map[string]string{
		`<!doctype html><html lang="en"><head><script src="a.js"></script></head></html>`: `<!doctype html><html lang="en"><head>` + tag + `<script src="a.js"></script></head></html>`,
		"<HTML>\n<HEAD data-x='1'>\n<title>x</title></HEAD></HTML>":                       "<HTML>\n<HEAD data-x='1'>" + tag + "\n<title>x</title></HEAD></HTML>",
		"<html><header>no head</header></html>":                                           "<html>" + tag + "<header>no head</header></html>",
		"<!DOCTYPE html><body class=a>hi</body>":                                          "<!DOCTYPE html>" + tag + "<body class=a>hi</body>",
		"plain":                                                                           tag + "plain",
	} {
		if got := string(embedInjectBridge([]byte(in))); got != want {
			t.Fatalf("inject %q -> %q", in, got)
		}
	}
}

func TestEmbedProxyHeadersBridgeRawPathsAndHost(t *testing.T) {
	var mu sync.Mutex
	type seen struct{ url, auth, host string }
	var requests []seen
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, seen{r.RequestURI, r.Header.Get("Authorization"), r.Header.Get("Accept-Encoding")})
		mu.Unlock()
		if r.RequestURI == "/" {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Etag", `"x"`)
			_, _ = w.Write([]byte("<html><head></head><body>console</body></html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(upstream.Close)
	_, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL), parentOrigins: []string{"http://127.0.0.1:4000"}})

	page, body := embedTestGet(t, base+"/", nil)
	if page.Header.Get("X-Frame-Options") != "" || page.Header.Get("Etag") != "" || page.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers %v", page.Header)
	}
	if !regexp.MustCompile(`frame-ancestors http://127\.0\.0\.1:4000$`).MatchString(page.Header.Get("Content-Security-Policy")) {
		t.Fatalf("csp %q", page.Header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(body, `<head><script src="/__rubban/bridge.js"></script>`) || page.ContentLength != int64(len(body)) {
		t.Fatalf("body %q length %d", body, page.ContentLength)
	}

	// What a script of the page asks for stays as the console sent it, HTML or not.
	if part, body := embedTestGet(t, base+"/", map[string]string{"Sec-Fetch-Dest": "empty"}); strings.Contains(body, "bridge.js") || part.Header.Get("Etag") != `"x"` {
		t.Fatalf("a piece of HTML got the bridge: %q", body)
	}

	_, api := embedTestGet(t, base+"/api/queues/%2F/orders?x=1&y", map[string]string{"Authorization": "Basic eDp5"})
	if api != "[]" {
		t.Fatalf("api %q", api)
	}
	mu.Lock()
	last := requests[len(requests)-1]
	mu.Unlock()
	if last != (seen{"/api/queues/%2F/orders?x=1&y", "Basic eDp5", "identity"}) {
		t.Fatalf("upstream saw %+v", last)
	}

	bridge, text := embedTestGet(t, base+"/__rubban/bridge.js", nil)
	if bridge.Header.Get("Content-Type") != "application/javascript; charset=utf-8" || !strings.Contains(text, "rubban:login") {
		t.Fatalf("bridge %v", bridge.Header)
	}

	// Another console is the same site (127.0.0.1) with another port: it is as foreign as another site.
	for _, site := range []string{"cross-site", "same-site"} {
		for _, path := range []string{"/__rubban/bridge.js", "/__rubban/login", "/api/queues", "/"} {
			for _, dest := range []string{"", "empty", "script", "image"} {
				res, text := embedTestGet(t, base+path, map[string]string{"Sec-Fetch-Site": site, "Sec-Fetch-Dest": dest})
				if res.StatusCode != 403 || strings.Contains(text, "rubban:login") {
					t.Fatalf("%s %s as %q got %d %q", site, path, dest, res.StatusCode, text)
				}
			}
		}
		if res, _ := embedTestGet(t, base+"/", map[string]string{"Sec-Fetch-Site": site, "Sec-Fetch-Dest": "iframe"}); res.StatusCode != 200 {
			t.Fatalf("the console in Rubban's own frame (%s) got %d", site, res.StatusCode)
		}
		post, _ := http.NewRequest("POST", base+"/api/queues", strings.NewReader("a=1"))
		post.Header.Set("Sec-Fetch-Site", site)
		post.Header.Set("Sec-Fetch-Dest", "iframe")
		res, err := http.DefaultClient.Do(post)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("a form another page posts into a frame (%s) got %d", site, res.StatusCode)
		}
	}
	for _, site := range []string{"same-origin", "none"} {
		if res, _ := embedTestGet(t, base+"/__rubban/bridge.js", map[string]string{"Sec-Fetch-Site": site}); res.StatusCode != 200 {
			t.Fatalf("%s bridge got %d", site, res.StatusCode)
		}
	}

	req, _ := http.NewRequest("GET", base+"/", nil)
	req.Host = fmt.Sprintf("attacker.example:%d", embedPortOf(t, base))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("rebinding host got %d", res.StatusCode)
	}
}

func TestEmbedProxyHTMLTooLargeAndPassThrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(strings.Repeat("x", 200)))
		case "/gone":
			w.WriteHeader(304)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("raw"))
		}
	}))
	t.Cleanup(upstream.Close)
	_, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL), parentOrigins: []string{"http://127.0.0.1:4000"}, maxHTMLBytes: 100})
	if res, body := embedTestGet(t, base+"/big", nil); res.StatusCode != 502 || !strings.Contains(body, "too large") {
		t.Fatalf("big %d %q", res.StatusCode, body)
	}
	if res, _ := embedTestGet(t, base+"/gone", nil); res.StatusCode != 304 {
		t.Fatalf("304 %d", res.StatusCode)
	}
	if _, body := embedTestGet(t, base+"/raw", nil); body != "raw" {
		t.Fatalf("raw %q", body)
	}
}

func TestEmbedProxyLoginEndpointNeedsCapabilityAndSameOrigin(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	_, base := embedTestProxy(t, embedProxyOptions{targetPort: 1, parentOrigins: []string{"http://127.0.0.1:4000"}, credentials: func(context.Context) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		reads++
		return map[string]any{"username": "fixture", "password": fmt.Sprintf("rotation-%d", reads)}, nil
	}})
	if res, _ := embedTestGet(t, base+"/__rubban/login", nil); res.StatusCode != 403 {
		t.Fatalf("no token %d", res.StatusCode)
	}
	token := embedTokenOf(t, base)
	headers := map[string]string{"X-Rubban-Embed-Token": token}
	if res, _ := embedTestGet(t, base+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": token, "Origin": "http://untrusted.example"}); res.StatusCode != 403 {
		t.Fatalf("foreign origin %d", res.StatusCode)
	}
	if res, _ := embedTestGet(t, base+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": strings.Repeat("0", 64)}); res.StatusCode != 403 {
		t.Fatalf("wrong token %d", res.StatusCode)
	}
	res, body := embedTestGet(t, base+"/__rubban/login", headers)
	var login map[string]any
	_ = json.Unmarshal([]byte(body), &login)
	if res.Header.Get("Cache-Control") != "no-store" || login["password"] != "rotation-1" {
		t.Fatalf("login %v %q", res.Header, body)
	}
	if _, body := embedTestGet(t, base+"/__rubban/login", headers); !strings.Contains(body, "rotation-2") {
		t.Fatalf("second read %q", body)
	}

	// A failing Secret read is a 502, never the credentials.
	_, failing := embedTestProxy(t, embedProxyOptions{targetPort: 1, parentOrigins: []string{"http://127.0.0.1:4000"}, credentials: func(context.Context) (any, error) { return nil, errors.New("nope") }})
	if res, _ := embedTestGet(t, failing+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": embedTokenOf(t, failing)}); res.StatusCode != 502 {
		t.Fatalf("failing credentials %d", res.StatusCode)
	}
	// Without credentials there is no token and the endpoint stays closed.
	_, plain := embedTestProxy(t, embedProxyOptions{targetPort: 1, parentOrigins: []string{"http://127.0.0.1:4000"}})
	if res, _ := embedTestGet(t, plain+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": strings.Repeat("0", 64)}); res.StatusCode != 403 {
		t.Fatalf("plain login %d", res.StatusCode)
	}
}

func TestEmbedProxyFollowsRestartedUpstream(t *testing.T) {
	serve := func() *httptest.Server {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"port": embedPortOf(t, server.URL), "method": r.Method})
		}))
		return server
	}
	upstream := serve()
	t.Cleanup(func() { upstream.Close() })
	var mu sync.Mutex
	var answers, lookups []int
	_, base := embedTestProxy(t, embedProxyOptions{parentOrigins: []string{"http://127.0.0.1:4000"}, target: func(context.Context) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		port := embedPortOf(t, upstream.URL)
		if len(answers) > 0 {
			port, answers = answers[0], answers[1:]
		}
		lookups = append(lookups, port)
		return port, nil
	}})
	portAnswer := func(res string) int {
		var v map[string]any
		if err := json.Unmarshal([]byte(res), &v); err != nil {
			t.Fatalf("%q: %v", res, err)
		}
		return int(v["port"].(float64))
	}
	live := embedPortOf(t, upstream.URL)
	if _, body := embedTestGet(t, base+"/api/overview", nil); portAnswer(body) != live {
		t.Fatalf("first answer %q", body)
	}

	// The tunnel dies and comes back on another port. The first lookup still names the dead port
	// (nobody has noticed yet); the retry's lookup gets the new one.
	upstream.Close()
	upstream = serve()
	mu.Lock()
	answers = []int{live}
	mu.Unlock()
	res, body := embedTestGet(t, base+"/api/overview", nil)
	fresh := embedPortOf(t, upstream.URL)
	if res.StatusCode != 200 || portAnswer(body) != fresh {
		t.Fatalf("recovered %d %q", res.StatusCode, body)
	}
	mu.Lock()
	if !reflect.DeepEqual(lookups, []int{live, live, fresh}) {
		t.Fatalf("lookups %v", lookups)
	}
	answers = []int{live}
	mu.Unlock()

	// A request with a body cannot be replayed: it fails honestly.
	post, err := http.Post(base+"/api/queues/%2F/x", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(post.Body)
	post.Body.Close()
	if post.StatusCode != 503 || !strings.Contains(string(text), "port forward is not answering") {
		t.Fatalf("post %d %q", post.StatusCode, text)
	}
	if _, body := embedTestGet(t, base+"/api/overview", nil); portAnswer(body) != fresh {
		t.Fatalf("after failure %q", body)
	}
}

func TestEmbedProxyAsksForItsOwnProcessOnEveryResponse(t *testing.T) {
	// The console's synchronous requests must not block Rubban's page, so every response from the
	// console's origin asks for an origin-keyed agent cluster, even when the console says otherwise.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Origin-Agent-Cluster", "?0")
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><head></head><body>console</body></html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(upstream.Close)
	credentials := func(context.Context) (any, error) { return map[string]string{"username": "u"}, nil }
	p, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL), parentOrigins: []string{"http://127.0.0.1:4000"}, credentials: credentials})
	_, failing := embedTestProxy(t, embedProxyOptions{parentOrigins: []string{"http://127.0.0.1:4000"},
		target: func(context.Context) (int, error) { return 0, errors.New("forward did not start") }})
	check := func(what string, res *http.Response, status int) {
		t.Helper()
		if values := res.Header.Values("Origin-Agent-Cluster"); res.StatusCode != status || len(values) != 1 || values[0] != "?1" {
			t.Errorf("%s: status %d, Origin-Agent-Cluster %q", what, res.StatusCode, res.Header.Values("Origin-Agent-Cluster"))
		}
	}
	page, _ := embedTestGet(t, base+"/", nil)
	check("console page", page, 200)
	api, _ := embedTestGet(t, base+"/api/overview", nil)
	check("console API", api, 200)
	bridge, _ := embedTestGet(t, base+embedBridgePath, nil)
	check("bridge script", bridge, 200)
	login, _ := embedTestGet(t, base+"/__rubban/login", map[string]string{"X-Rubban-Embed-Token": p.loginToken})
	check("login", login, 200)
	refused, _ := embedTestGet(t, base+"/__rubban/login", nil)
	check("login without the token", refused, 403)
	down, _ := embedTestGet(t, failing+"/", nil)
	check("forward down", down, 503)
	waiting, _ := embedTestGet(t, failing+"/", map[string]string{"Sec-Fetch-Dest": "iframe"})
	check("waiting page", waiting, 503)
	req, _ := http.NewRequest("GET", base+"/", nil)
	req.Host = fmt.Sprintf("attacker.example:%d", p.port)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	check("wrong Host", res, 403)
}

func TestEmbedProxyStalledStreamTimesOut(t *testing.T) {
	// A stream of the port forward stalls without closing: the first request on it never gets an
	// answer. A GET is retried once on a fresh connection and answered; a request with a body
	// cannot be replayed, so it fails once the timeout passes instead of waiting forever.
	release := make(chan struct{})
	var mu sync.Mutex
	stalls := 1
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		stalled := stalls > 0 || r.Method == http.MethodPost
		if stalls > 0 {
			stalls--
		}
		mu.Unlock()
		if stalled {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() { close(release) }) // runs first, so Close never waits on a stalled handler
	var logged []string
	_, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL), parentOrigins: []string{"http://127.0.0.1:4000"},
		responseTimeout: 300 * time.Millisecond,
		log: func(m string) {
			mu.Lock()
			logged = append(logged, m)
			mu.Unlock()
		}})

	start := time.Now()
	res, body := embedTestGet(t, base+"/api/vhosts", nil)
	if res.StatusCode != 200 || body != "ok" {
		t.Fatalf("GET %d %q", res.StatusCode, body)
	}
	if took := time.Since(start); took < 300*time.Millisecond || took > 5*time.Second {
		t.Fatalf("GET answered after %v", took)
	}

	post, err := http.Post(base+"/api/queues/%2F/x", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(post.Body)
	_ = post.Body.Close()
	if post.StatusCode != 503 || !strings.Contains(string(text), "timeout awaiting response headers") {
		t.Fatalf("POST %d %q", post.StatusCode, text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logged) != 1 || !strings.HasPrefix(logged[0], "Console request POST /api/queues/%2F/x failed: ") {
		t.Fatalf("log %v", logged)
	}
}

// A tunnel that does not answer is 503, which a console takes for "try again later" (RabbitMQ's page
// never asks again after a 502). Where the browser loads a page it gets one that waits.
func TestEmbedProxyAsksToTryAgainWithoutATunnel(t *testing.T) {
	var logged []string
	var mu sync.Mutex
	_, base := embedTestProxy(t, embedProxyOptions{parentOrigins: []string{"http://127.0.0.1:4000"}, name: "orders<mq>",
		target: func(context.Context) (int, error) { return 0, errors.New("forward did not <start>") },
		log: func(m string) {
			mu.Lock()
			logged = append(logged, m)
			mu.Unlock()
		}})
	res, body := embedTestGet(t, base+"/x?password=hunter2", nil)
	if res.StatusCode != 503 || res.Header.Get("Retry-After") != "2" || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || body != "The port forward is not answering: forward did not <start>" {
		t.Fatalf("%d %v %q", res.StatusCode, res.Header, body)
	}
	mu.Lock()
	if len(logged) != 1 || logged[0] != "Console request GET /x failed: forward did not <start>" {
		t.Fatalf("log %v", logged)
	}
	mu.Unlock()

	const notStarted = "The port forward to services/x:80 did not start: no pod"
	_, other := embedTestProxy(t, embedProxyOptions{target: func(context.Context) (int, error) { return 0, errors.New(notStarted) }})
	if _, body := embedTestGet(t, other+"/x", nil); body != notStarted {
		t.Fatalf("%q", body)
	}

	for how, headers := range map[string]map[string]string{"a frame": {"Sec-Fetch-Dest": "iframe"}, "a browser that does not say": {"Accept": "text/html,*/*"}} {
		res, body := embedTestGet(t, base+"/ui/", headers)
		if res.StatusCode != 503 || res.Header.Get("Retry-After") != "2" || res.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %v", how, res.StatusCode, res.Header)
		}
		if !strings.Contains(body, "Waiting for orders&lt;mq&gt;…") || !strings.Contains(body, "forward did not &lt;start&gt;") || !strings.Contains(body, `<script src="/__rubban/bridge.js" data-waiting="reload">`) {
			t.Fatalf("%s: %s", how, body)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors http://127.0.0.1:4000") {
			t.Fatalf("%s: %s", how, csp)
		}
	}
	if _, body := embedTestGet(t, base+"/x", map[string]string{"Sec-Fetch-Dest": "empty", "Accept": "text/html"}); strings.Contains(body, "<html") {
		t.Fatalf("a script of the page got a page: %s", body)
	}
	// A form that was posted must not be posted again: its address is loaded.
	post, _ := http.NewRequest("POST", base+"/login", strings.NewReader("a=1"))
	post.Header.Set("Sec-Fetch-Dest", "iframe")
	posted, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(posted.Body)
	posted.Body.Close()
	if posted.StatusCode != 503 || !strings.Contains(string(text), `data-waiting="load"`) {
		t.Fatalf("a posted form: %d %s", posted.StatusCode, text)
	}

	// A console whose context moved says that, and not that the port forward does not answer.
	_, moved := embedTestProxy(t, embedProxyOptions{target: func(context.Context) (int, error) {
		return 0, consoleMoved{"“dev” now points at another cluster."}
	}})
	if res, body := embedTestGet(t, moved+"/x", nil); res.StatusCode != 503 || body != "“dev” now points at another cluster." {
		t.Fatalf("moved: %d %q", res.StatusCode, body)
	}
}

// A page that loads itself over and over (RabbitMQ's does while its version check gets an error) is
// slowed down; other pages and what the page's scripts ask for are not.
func TestEmbedProxySlowsAPageThatKeepsLoadingItself(t *testing.T) {
	var mu sync.Mutex
	pages := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pages++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head></head></html>"))
	}))
	t.Cleanup(upstream.Close)
	p, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL)})
	frame := map[string]string{"Sec-Fetch-Dest": "iframe"}
	for i := range embedLoadLimit {
		if res, _ := embedTestGet(t, base+"/", frame); res.StatusCode != 200 {
			t.Fatalf("load %d: %d", i+1, res.StatusCode)
		}
	}
	res, body := embedTestGet(t, base+"/", frame)
	if res.StatusCode != 503 || !strings.Contains(body, "keeps loading its page again") {
		t.Fatalf("one load too many: %d %s", res.StatusCode, body)
	}
	if res, _ := embedTestGet(t, base+"/", nil); res.StatusCode != 200 {
		t.Fatalf("a request of the page: %d", res.StatusCode)
	}
	p.loadsMu.Lock()
	for i := range p.loads {
		p.loads[i] = p.loads[i].Add(-embedLoadTime)
	}
	p.loadsMu.Unlock()
	if res, _ := embedTestGet(t, base+"/", frame); res.StatusCode != 200 {
		t.Fatalf("after a pause: %d", res.StatusCode)
	}
	for range embedLoadLimit * 2 {
		for _, path := range []string{"/a", "/b"} { // a user clicking around
			if res, _ := embedTestGet(t, base+path, frame); res.StatusCode != 200 {
				t.Fatalf("%s: %d", path, res.StatusCode)
			}
		}
	}
	if pages != embedLoadLimit+2+4*embedLoadLimit {
		t.Fatalf("the console was asked %d times", pages)
	}
}

// 127.0.0.1 has one cookie jar for every port, so each console's cookies are renamed there: two
// consoles neither see nor overwrite each other's, and what a cookie needs HTTPS for is dropped.
func TestEmbedProxyKeepsTheCookiesOfConsolesApart(t *testing.T) {
	var mu sync.Mutex
	saw := map[string]string{}
	serve := func(name string) string {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			saw[name] = strings.Join(r.Header.Values("Cookie"), " + ")
			mu.Unlock()
			w.Header().Add("Set-Cookie", "session="+name+"; Path=/admin; HttpOnly; Max-Age=60; SameSite=Strict")
			w.Header().Add("Set-Cookie", "__Host-id=a=b; path=/; Secure; SameSite=None; Domain=storage.example; Partitioned")
		}))
		t.Cleanup(upstream.Close)
		_, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL)})
		return base
	}
	one, two := serve("one"), serve("two")
	prefix := fmt.Sprintf("rbn%d_", embedPortOf(t, one))
	res, _ := embedTestGet(t, one+"/admin", nil)
	want := []string{prefix + "session=one; Path=/admin; HttpOnly; Max-Age=60; SameSite=Strict", prefix + "__Host-id=a=b; path=/; SameSite=Lax"}
	if got := res.Header.Values("Set-Cookie"); !reflect.DeepEqual(got, want) {
		t.Fatalf("cookies %q", got)
	}
	// The browser sends every cookie of 127.0.0.1 to each of them, Rubban's own and other programs' too.
	jar := fmt.Sprintf("%ssession=one; rbn%d_session=two; other=1; %s__Host-id=a=b", prefix, embedPortOf(t, two), prefix)
	embedTestGet(t, one+"/admin", map[string]string{"Cookie": jar})
	embedTestGet(t, two+"/admin", map[string]string{"Cookie": jar})
	mu.Lock()
	defer mu.Unlock()
	if saw["one"] != "session=one; __Host-id=a=b" || saw["two"] != "session=two" {
		t.Fatalf("the consoles saw %q", saw)
	}
}

func TestEmbedProxyPassesOnOnlyWhatAConsoleAllows(t *testing.T) {
	var mu sync.Mutex
	var reached []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		reached = append(reached, r.Method+" "+r.RequestURI)
	}))
	t.Cleanup(upstream.Close)
	_, base := embedTestProxy(t, embedProxyOptions{targetPort: embedPortOf(t, upstream.URL), readOnly: true, paths: []string{"/ui/", "/cluster/status", "/$"}})
	ask := func(method, uri string) (int, string) {
		t.Helper()
		conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// Written by hand: the stock client would tidy the path up first.
		fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\nContent-Length: 0\r\n\r\n", method, uri, strings.TrimPrefix(base, "http://"))
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	for _, c := range []struct {
		method, uri string
		want        int
	}{
		{"GET", "/", 200}, {"HEAD", "/", 200}, {"GET", "/?x=/col/delete", 200}, {"GET", "/ui/index.html", 200}, {"GET", "/ui/a%2Fb", 200},
		{"GET", "/cluster/status?pretty=y", 200}, {"GET", "/__rubban/bridge.js", 200},
		{"POST", "/ui/index.html", 403}, {"DELETE", "/", 403}, {"GET", "/col/delete?collection=x", 403}, {"GET", "/ui", 403},
		{"GET", "/ui/../col/delete", 403}, {"GET", "/ui/%2e%2e/col/delete", 403}, {"GET", "/ui/..%2Fcol%2Fdelete", 403}, {"GET", "/ui//col/delete", 403},
		{"GET", "/ui/..%5Ccol%5Cdelete", 403}, {"GET", "//col/delete", 403},
	} {
		status, body := ask(c.method, c.uri)
		if status != c.want || (c.want == 403 && !strings.HasPrefix(body, "Rubban ")) {
			t.Errorf("%s %s: %d %q", c.method, c.uri, status, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reached) != 6 {
		t.Fatalf("the console was asked for %q", reached)
	}
}

// The bridge asks whether the console answers, and since when a request did not get through.
func TestEmbedProxySaysWhetherTheConsoleAnswers(t *testing.T) {
	var mu sync.Mutex
	stalled := false
	probes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		wait := stalled
		if r.Method == http.MethodHead {
			probes++
		}
		mu.Unlock()
		if wait {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(404) // any answer says the console is there
	}))
	t.Cleanup(upstream.Close)
	port := embedPortOf(t, upstream.URL)
	var broken error
	_, base := embedTestProxy(t, embedProxyOptions{probeTimeout: 100 * time.Millisecond, target: func(context.Context) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return port, broken
	}})
	ask := func() (int, float64) {
		t.Helper()
		res, body := embedTestGet(t, base+"/__rubban/alive", nil)
		var v map[string]any
		if err := json.Unmarshal([]byte(body), &v); err != nil || v["ok"] != (res.StatusCode == 200) || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("alive %d %q", res.StatusCode, body)
		}
		return res.StatusCode, v["lost"].(float64)
	}
	if status, lost := ask(); status != 200 || lost != -1 || probes != 1 {
		t.Fatalf("a console that answers: %d, lost %v, %d probes", status, lost, probes)
	}
	mu.Lock()
	stalled = true
	mu.Unlock()
	if status, _ := ask(); status != 503 {
		t.Fatalf("a console that answers nothing: %d", status)
	}
	mu.Lock()
	stalled, broken = false, errors.New("forward did not start")
	mu.Unlock()
	embedTestGet(t, base+"/api/overview", nil)
	time.Sleep(20 * time.Millisecond)
	if status, lost := ask(); status != 503 || lost < 20 || lost > 5000 {
		t.Fatalf("without a tunnel: %d, lost %v", status, lost)
	}
	mu.Lock()
	broken = nil
	mu.Unlock()
	if status, lost := ask(); status != 200 || lost < 20 {
		t.Fatalf("back again: %d, lost %v", status, lost)
	}
}
