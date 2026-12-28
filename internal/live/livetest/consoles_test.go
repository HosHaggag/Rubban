package livetest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// throughPod sends one request to a pod's port the way kubectl port-forward does and returns the
// whole answer as text.
func throughPod(t *testing.T, s *Server, namespace, pod string, port int, request string) string {
	t.Helper()
	conn, ctx := dialSession(t, s, fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/portforward?ports=%d", namespace, pod, port), portForwardProtocol)
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	c := &spdyTestClient{t: t, nc: nc, r: bufio.NewReader(nc)}
	c.synStream(1, map[string]string{"streamtype": "error", "port": fmt.Sprint(port), "requestid": "0"}, false)
	c.synStream(3, map[string]string{"streamtype": "data", "port": fmt.Sprint(port), "requestid": "0"}, false)
	c.data(3, request, true)
	answer := ""
	for {
		typ, id, flags, payload := c.next()
		if typ == 0 && id == 3 {
			answer += string(payload)
			if flags&spdyFlagFin != 0 {
				return answer
			}
		}
	}
}

func TestAHandlerBehindAPodsPortAnswersThroughEveryPortForward(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 20, 1)
	SeedCluster(s, time.Now())
	SeedRabbitMQ(s, time.Now())
	hits := 0
	s.ServePod("ns-00", "app-1-7c66c444db-00001", 9000, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprintf(w, "hit %d", hits)
	}))
	get := func(path string) string { return "GET " + path + " HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n" }
	if a := throughPod(t, s, "ns-00", "app-1-7c66c444db-00001", 9000, get("/a%2Fb?q=1")); !strings.HasSuffix(a, "hit 1") {
		t.Fatalf("first %q", a)
	}
	// The connection is gone, the handler remembers; another port of the pod answers as before.
	if n := s.CutSessions(); n != 0 && n != 1 {
		t.Fatalf("cut %d sessions", n)
	}
	if a := throughPod(t, s, "ns-00", "app-1-7c66c444db-00001", 9000, get("/again")); !strings.HasSuffix(a, "hit 2") {
		t.Fatalf("second %q", a)
	}
	if a := throughPod(t, s, "ns-00", "app-1-7c66c444db-00001", 8080, get("/x")); !strings.Contains(a, "fakeapi ns-00/app-1-7c66c444db-00001:8080 GET /x") {
		t.Fatalf("another port %q", a)
	}
	if a := throughPod(t, s, "mq", "orders-mq-server-0", ConsolePort, get("/api/overview")); !strings.HasPrefix(a, "HTTP/1.1 401") {
		t.Fatalf("console without a login %q", a)
	}
	for _, want := range []string{"/_fakeapi/pods/ns-00/app-1-7c66c444db-00001:9000/a%2Fb?q=1", "/_fakeapi/pods/mq/orders-mq-server-0:15672/api/overview"} {
		if s.Count(func(path string) bool { return path == want }) != 1 {
			t.Errorf("the request log has no %s", want)
		}
	}
}

func TestChurnLeavesTheRabbitMQNamespacesAlone(t *testing.T) {
	s := New()
	defer s.Close()
	SeedCluster(s, time.Now())
	SeedRabbitMQ(s, time.Now())
	before := s.rv
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	Churn(ctx, s, "Pod", 1000)
	if s.rv != before {
		t.Fatalf("%d changes to pods that keep still", s.rv-before)
	}
}

func TestQueueConsoleAnswersItsLoginOnly(t *testing.T) {
	console := httptest.NewServer(QueueConsole("u", "p", 0))
	defer console.Close()
	ask := func(user, password, path string) (int, string) {
		req, _ := http.NewRequest("GET", console.URL+path, nil)
		req.SetBasicAuth(user, password)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, strings.TrimSpace(string(body))
	}
	if code, _ := ask("u", "wrong", "/api/whoami"); code != 401 {
		t.Fatalf("wrong password %d", code)
	}
	if code, body := ask("u", "p", "/api/whoami"); code != 200 || !strings.Contains(body, `"name":"u"`) {
		t.Fatalf("whoami %d %s", code, body)
	}
	_, first := ask("u", "p", "/api/queues/%2F/orders")
	_, second := ask("u", "p", "/api/queues/%2F/orders")
	if first == second || !strings.Contains(first, `"name":"orders"`) {
		t.Fatalf("a queue's numbers move: %s, %s", first, second)
	}
}

func TestFormConsoleSignsInWithItsTokenAndSendsOthersToTheForm(t *testing.T) {
	console := httptest.NewServer(FormConsole("Storage admin", "u", "p"))
	defer console.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	read := func(res *http.Response, err error) (string, string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.Request.URL.RequestURI(), string(body)
	}
	at, form := read(client.Get(console.URL + "/files?path=/x"))
	if at != "/login" || !strings.Contains(form, `id="password"`) {
		t.Fatalf("without a session: %s %s", at, form)
	}
	token := func(page string) string {
		return regexp.MustCompile(`name="csrf_token" value="([a-f0-9]+)"`).FindStringSubmatch(page)[1]
	}
	post := func(password, token string) (string, string) {
		return read(client.PostForm(console.URL+"/login", url.Values{"username": {"u"}, "password": {password}, "csrf_token": {token}}))
	}
	at, refused := post("wrong", token(form))
	if !strings.HasPrefix(at, "/login?error=") || !strings.Contains(refused, "Invalid username or password") {
		t.Fatalf("a wrong password led to %s", at)
	}
	if at, _ := post("p", token(form)); !strings.HasPrefix(at, "/login?error=") {
		t.Fatalf("the token of an older form led to %s", at)
	}
	_, form = read(client.Get(console.URL + "/login"))
	if at, page := post("p", token(form)); at != "/admin" || !strings.Contains(page, `href="/logout"`) {
		t.Fatalf("a right login led to %s", at)
	}
	if at, page := read(client.Get(console.URL + "/files?path=/x")); at != "/files?path=/x" || !strings.Contains(page, "<p id=\"path\">/x</p>") {
		t.Fatalf("with a session: %s %s", at, page)
	}
	if at, _ := read(client.Get(console.URL + "/logout")); at != "/login" {
		t.Fatalf("logout led to %s", at)
	}
	if at, _ := read(client.Get(console.URL + "/admin")); at != "/login" {
		t.Fatalf("after the logout /admin led to %s", at)
	}
}
