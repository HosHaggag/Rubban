package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/live/livetest"
)

func TestContextPrintsFollowTheClusterAndUserNotTheName(t *testing.T) {
	doc := func(server, token string) kobj.Obj {
		var v kobj.Obj
		_ = json.Unmarshal(fmt.Appendf(nil, `{"contexts":[{"name":"swap","context":{"cluster":"c","user":"u"}},{"name":"other","context":{"cluster":"o","user":"u"}}],
			"clusters":[{"name":"c","cluster":{"server":%q}},{"name":"o","cluster":{"server":"https://o"}}],
			"users":[{"name":"u","user":{"token":%q,"auth-provider":{"name":"oidc","config":{"id-token":"rotates"}}}}]}`, server, token), &v)
		return v
	}
	a := contextPrints(doc("https://a", "t1"))
	if len(a) != 2 || a["swap"].Server == "" || a["swap"].User == "" {
		t.Fatalf("prints %v", a)
	}
	if moved, refreshed := changedContexts(a, contextPrints(doc("https://a", "t1"))); len(moved)+len(refreshed) != 0 {
		t.Fatalf("an unchanged kubeconfig changed %v %v", moved, refreshed)
	}
	if moved, refreshed := changedContexts(a, contextPrints(doc("https://b", "t1"))); !reflect.DeepEqual(moved, []string{"swap"}) || len(refreshed) != 0 {
		t.Fatalf("a new server must move only swap, got %v %v", moved, refreshed)
	}
	if moved, refreshed := changedContexts(a, contextPrints(doc("https://a", "t2"))); len(moved) != 0 || !reflect.DeepEqual(refreshed, []string{"other", "swap"}) {
		t.Fatalf("a token rewritten in place refreshes every context using it and moves none, got %v %v", moved, refreshed)
	}
	rotated := doc("https://a", "t1")
	kobj.ObjOf(kobj.ObjOf(kobj.ObjOf(kobj.ListOf(rotated["users"])[0])["user"])["auth-provider"])["config"] = kobj.Obj{"id-token": "new"}
	if moved, refreshed := changedContexts(a, contextPrints(rotated)); len(moved)+len(refreshed) != 0 {
		t.Fatalf("an auth provider refreshing its token is not a new identity, got %v %v", moved, refreshed)
	}
	// `kubectl config set-context --current --namespace=x` (kubens) rewrites only the context's
	// default namespace: the same cluster, nothing to reconnect.
	ns := doc("https://a", "t1")
	kobj.ObjOf(kobj.ObjOf(kobj.ListOf(ns["contexts"])[0])["context"])["namespace"] = "payments"
	if moved, refreshed := changedContexts(a, contextPrints(ns)); len(moved)+len(refreshed) != 0 {
		t.Fatalf("a new default namespace is not another cluster, got %v %v", moved, refreshed)
	}
	if moved, _ := changedContexts(a, map[string]contextIdentity{}); !reflect.DeepEqual(moved, []string{"other", "swap"}) {
		t.Fatalf("contexts removed from the kubeconfig are forgotten, got %v", moved)
	}
	if moved, _ := changedContexts(nil, a); !reflect.DeepEqual(moved, []string{"other", "swap"}) {
		t.Fatalf("no earlier reading forgets every context, got %v", moved)
	}
}

// minikube writes the time of its last start into an extension of the context and of the cluster:
// `minikube start` on the same cluster is not a move. A new address is one, also on the same host with
// the same certificate authority: a deleted and re-created minikube looks exactly like that.
func TestExtensionsAreNotWhereAContextLeads(t *testing.T) {
	doc := func(server, started, audience string) map[string]contextIdentity {
		var v kobj.Obj
		if err := json.Unmarshal(fmt.Appendf(nil, `{"contexts":[{"name":"minikube","context":{"cluster":"minikube","user":"minikube",
				"extensions":[{"name":"context_info","extension":{"last-update":%q,"provider":"minikube.sigs.k8s.io"}}]}}],
			"clusters":[{"name":"minikube","cluster":{"server":%q,"certificate-authority":"/home/me/.minikube/ca.crt",
				"extensions":[{"name":"cluster_info","extension":{"last-update":%q}},{"name":"client.authentication.k8s.io/exec","extension":{"audience":%q}}]}}],
			"users":[{"name":"minikube","user":{"client-certificate":"/home/me/.minikube/client.crt"}}]}`, started, server, started, audience), &v); err != nil {
			t.Fatal(err)
		}
		return contextPrints(v)
	}
	const address = "https://192.168.49.2:8443"
	first := doc(address, "Mon, 28 Dec 2026 10:00:00 +03", "a")
	if moved, refreshed := changedContexts(first, doc(address, "Mon, 28 Dec 2026 18:30:00 +03", "a")); len(moved)+len(refreshed) != 0 {
		t.Fatalf("the same cluster started again: moved %v, refreshed %v", moved, refreshed)
	}
	if moved, _ := changedContexts(first, doc("https://192.168.49.2:32771", "Mon, 28 Dec 2026 10:00:00 +03", "a")); len(moved) != 1 {
		t.Fatal("another port is another server")
	}
	// client-go hands this one extension to the sign-in command: other credentials, the same server.
	if moved, refreshed := changedContexts(first, doc(address, "Mon, 28 Dec 2026 10:00:00 +03", "b")); len(moved) != 0 || len(refreshed) != 1 {
		t.Fatalf("a new setting of the sign-in command: moved %v, refreshed %v", moved, refreshed)
	}
}

func TestForgetKeysDropsOnlyThatContext(t *testing.T) {
	m := map[string]int{"swap": 1, "swap\x00ns": 2, "swapped\x00ns": 3, "other\x00swap": 4}
	ForgetKeys(m, "swap")
	if !reflect.DeepEqual(m, map[string]int{"swapped\x00ns": 3, "other\x00swap": 4}) {
		t.Fatalf("left %v", m)
	}
}

// swapCluster is a backend whose context "swap" points at cluster a or b, as the kubeconfig says.
type swapCluster struct {
	a, b  *livetest.Server
	which atomic.Value // "a" or "b"
	token atomic.Value // the user's token in the kubeconfig
	h     *lvHarness
	mu    sync.Mutex
	made  []*lvProxy
}

func newSwapCluster(t *testing.T, poll time.Duration) *swapCluster {
	s := &swapCluster{a: livetest.New(), b: livetest.New()}
	t.Cleanup(func() { s.a.Close(); s.b.Close() })
	s.which.Store("a")
	s.token.Store("t1")
	s.a.Put("ADDED", lvConfigMap("app", "cluster", "a"))
	s.b.Put("ADDED", lvConfigMap("app", "cluster", "b"))
	url := func() string {
		if s.which.Load() == "b" {
			return s.b.BaseURL()
		}
		return s.a.BaseURL()
	}
	s.h = newLVHarness(t, func(o *lvOptions) {
		o.poll = poll
		o.runner = func(args []string) Result {
			if len(args) >= 2 && args[0] == "config" && args[1] == "view" {
				return Result{Stdout: fmt.Sprintf(`{"current-context":"swap","contexts":[{"name":"swap","context":{"cluster":"swap-cluster","user":"swap-user"}}],
					"clusters":[{"name":"swap-cluster","cluster":{"server":%q}}],"users":[{"name":"swap-user","user":{"token":%q}}]}`, url(), s.token.Load())}
			}
			return Result{Stdout: "{}"}
		}
		o.starter = func(h *lvHarness) live.ProxyStarter {
			return live.StarterFunc(func(context.Context, string) (live.Proxy, error) {
				p := &lvProxy{url: url(), done: make(chan struct{})}
				s.mu.Lock()
				s.made = append(s.made, p)
				s.mu.Unlock()
				return p, nil
			})
		}
	})
	return s
}

func (s *swapCluster) listed(t *testing.T) string {
	t.Helper()
	list := s.h.get("/api/resources?context=swap&namespace=default&resource=configmaps")
	items := kobj.ListOf(list.Value["items"])
	if list.Status != 200 || len(items) != 1 {
		t.Fatalf("list %d %s", list.Status, list.Raw)
	}
	return kobj.StrOf(kobj.ObjOf(kobj.ObjOf(items[0])["data"])["cluster"])
}

// T-021: an import (or a removal) that changes what a context name resolves to must stop that
// context's proxy, so reads go to the cluster kubectl writes now reach.
func TestImportThatChangesAContextMovesItsReadsToTheNewCluster(t *testing.T) {
	s := newSwapCluster(t, 0)
	if s.h.get("/api/contexts").Status != 200 {
		t.Fatal("contexts")
	}
	if got := s.listed(t); got != "a" {
		t.Fatalf("first read from %s", got)
	}
	s.which.Store("b")
	body, _ := json.Marshal(map[string]any{"name": "x", "source": "paste", "content": "apiVersion: v1\nkind: Config\nclusters: [{name: x-cluster, cluster: {server: 'https://x'}}]\nusers: [{name: x-user, user: {}}]\ncontexts: [{name: x, context: {cluster: x-cluster, user: x-user}}]\n"})
	req, _ := http.NewRequest("POST", s.h.conn.URL+"/api/kubeconfigs", bytes.NewReader(body))
	req.Header.Set("X-Rubban-Token", s.h.conn.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("import %d", res.StatusCode)
	}
	before := s.a.Count(func(string) bool { return true })
	if got := s.listed(t); got != "b" {
		t.Fatalf("after the kubeconfig changed, reads still came from cluster %s", got)
	}
	if after := s.a.Count(func(string) bool { return true }); after != before {
		t.Fatalf("the old cluster received %d requests", after-before)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !(s.made[0].stopped.Load() > 0) {
		t.Fatal("the old proxy must be stopped")
	}
}

// A token rewritten in place (a CLI refreshing it in the kubeconfig) restarts the proxy with the new
// credentials and forgets nothing: the context still means the same cluster, so nothing reloads.
func TestTokenRewrittenInPlaceRestartsTheProxyOnly(t *testing.T) {
	s := newSwapCluster(t, 0)
	s.h.get("/api/contexts")
	if got := s.listed(t); got != "a" {
		t.Fatalf("first read from %s", got)
	}
	s.token.Store("t2")
	if got := s.h.b.checkIdentities(context.Background(), true); len(got) != 0 {
		t.Fatalf("a new token forgot %v", got)
	}
	s.mu.Lock()
	stopped := s.made[0].stopped.Load() > 0
	s.mu.Unlock()
	if !stopped {
		t.Fatal("the proxy holding the old token must stop")
	}
	if got := s.listed(t); got != "a" {
		t.Fatalf("read from %s", got)
	}
}

// The user's own kubeconfig rewritten on disk while Rubban runs (a cloud CLI pointing the context
// at another cluster) is noticed by the poll.
func TestKubeconfigEditedOnDiskMovesReadsToTheNewCluster(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", file)
	s := newSwapCluster(t, 20*time.Millisecond)
	s.h.get("/api/contexts")
	if got := s.listed(t); got != "a" {
		t.Fatalf("first read from %s", got)
	}
	s.which.Store("b")
	if err := os.WriteFile(file, []byte("bb"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.listed(t) != "b" {
		if time.Now().After(deadline) {
			t.Fatal("reads stayed on the old cluster after the kubeconfig file changed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A kubeconfig kubectl refuses to load (an editor caught between truncate and write, a file locked by
// its writer on Windows) forgets nothing: one bad read must not drop every cluster, and the good
// reading after it must not either. A kubectl that did not answer forgets nothing too.
func TestCheckIdentitiesKeepsEveryContextThroughAnUnloadableKubeconfig(t *testing.T) {
	var mode atomic.Value
	mode.Store("ok")
	var reads atomic.Int32
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", Runner: func(ctx context.Context, _ string, _ []string, _ RunOptions) (Result, error) {
		reads.Add(1)
		switch mode.Load() {
		case "broken":
			return Result{Code: 1, Stderr: `error: error loading config file "x": yaml: line 3: could not find expected ':'`}, nil
		case "garbled":
			return Result{Stdout: `{"contexts":[`}, nil
		case "slow":
			<-ctx.Done()
			return Result{}, ctx.Err()
		}
		return Result{Stdout: `{"contexts":[{"name":"a","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":"https://a"}}],"users":[]}`}, nil
	}})
	defer b.Close()
	ctx := context.Background()
	if got := b.checkIdentities(ctx, true); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("first reading forgets what it finds, got %v", got)
	}
	mode.Store("slow")
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if got := b.checkIdentities(short, true); len(got) != 0 {
		t.Fatalf("a kubectl that did not answer forgot %v", got)
	}
	for _, m := range []string{"broken", "garbled"} {
		mode.Store(m)
		if got := b.checkIdentities(ctx, true); len(got) != 0 {
			t.Fatalf("%s: an unloadable kubeconfig forgot %v", m, got)
		}
		mode.Store("ok")
		if got := b.checkIdentities(ctx, true); len(got) != 0 {
			t.Fatalf("%s: the good reading after a bad one forgot %v", m, got)
		}
	}
}

// The poll reads a change only once the files held still for one poll, and never runs kubectl
// while nothing changed.
func TestIdentityPollReadsAChangeOnceTheFilesHoldStill(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", file)
	var reads atomic.Int32
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", IdentityPoll: time.Hour, Runner: func(context.Context, string, []string, RunOptions) (Result, error) {
		reads.Add(1)
		return Result{Stdout: `{"contexts":[]}`}, nil
	}})
	defer b.Close()
	ctx := context.Background()
	b.checkIdentities(ctx, true)
	for range 3 {
		b.checkIdentities(ctx, false)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("polls with no change ran kubectl %d times", n-1)
	}
	if err := os.WriteFile(file, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.checkIdentities(ctx, false)
	if err := os.WriteFile(file, []byte("half and the rest"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.checkIdentities(ctx, false)
	if n := reads.Load(); n != 1 {
		t.Fatal("a file still being written was read")
	}
	b.checkIdentities(ctx, false)
	if n := reads.Load(); n != 2 {
		t.Fatalf("a file that held still for one poll was not read (%d reads)", n)
	}
}

// What starts by a context's name right after the kubeconfig was rewritten must not be told the
// server of the last reading: ServerNow reads the files again when they changed, and only then.
func TestServerNowReadsAChangedKubeconfigAtOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", file)
	var url atomic.Value
	url.Store("https://a")
	var reads atomic.Int32
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", IdentityPoll: time.Hour, Runner: func(context.Context, string, []string, RunOptions) (Result, error) {
		reads.Add(1)
		return Result{Stdout: fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}]}`, url.Load())}, nil
	}})
	defer b.Close()
	ctx := context.Background()
	first := b.ServerNow(ctx, "dev")
	if first == "" || first == "gone" || b.ServerNow(ctx, "dev") != first || reads.Load() != 1 {
		t.Fatalf("first answer %q after %d readings", first, reads.Load())
	}
	url.Store("https://b")
	if err := os.WriteFile(file, []byte("b, later"), 0o600); err != nil {
		t.Fatal(err)
	}
	if before, _ := b.ServerAt("dev"); before != first {
		t.Fatal("ServerAt answers from the last reading")
	}
	if now := b.ServerNow(ctx, "dev"); now == first || now == "gone" || reads.Load() != 2 {
		t.Fatalf("after the change %q (first %q), %d readings", now, first, reads.Load())
	}
}

// K1: sessions that stay connected learn when their context name comes to mean another server, and
// only then: not on the first reading, not on new credentials for the same server; and they learn
// when the name points back at the server they were opened against.
func TestFollowServerReportsMovesAndReturns(t *testing.T) {
	var server, token atomic.Value
	server.Store("https://a")
	token.Store("t1")
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", Runner: func(context.Context, string, []string, RunOptions) (Result, error) {
		return Result{Stdout: fmt.Sprintf(`{"contexts":[{"name":"a","context":{"cluster":"c","user":"u"}}],"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[{"name":"u","user":{"token":%q}}]}`, server.Load(), token.Load())}, nil
	}})
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reports := make(chan bool, 8)
	// Opened before the first reading, like a session restored at start.
	if now, _ := b.ServerAt("a"); now != "" {
		t.Fatalf("before any reading ServerAt says %q", now)
	}
	followed := make(chan struct{})
	go func() { defer close(followed); b.FollowServer(ctx, "a", func(moved bool) { reports <- moved }) }()
	expect := func(want bool, what string) {
		t.Helper()
		select {
		case got := <-reports:
			if got != want {
				t.Fatalf("%s: reported moved=%v", what, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: nothing reported", what)
		}
	}
	quiet := func(what string) {
		t.Helper()
		select {
		case got := <-reports:
			t.Fatalf("%s: reported moved=%v", what, got)
		case <-time.After(100 * time.Millisecond):
		}
	}
	time.Sleep(20 * time.Millisecond) // let FollowServer take its starting point
	b.checkIdentities(ctx, true)
	quiet("the first reading has nothing to compare with")
	first, _ := b.ServerAt("a")
	token.Store("t2")
	b.checkIdentities(ctx, true)
	quiet("new credentials for the same server are not another cluster")
	server.Store("https://b")
	b.checkIdentities(ctx, true)
	expect(true, "the name now means another server")
	if now, _ := b.ServerAt("a"); now == first || now == "" {
		t.Fatalf("ServerAt did not change: %q", now)
	}
	server.Store("https://a")
	b.checkIdentities(ctx, true)
	expect(false, "the name means the first server again")
	server.Store("https://b")
	b.checkIdentities(ctx, true)
	expect(true, "moved away a second time")
	cancel()
	<-followed
}

// GET /api/contexts reads the kubeconfig once: the reading that checks identities is the list.
func TestContextsListRunsKubectlOnce(t *testing.T) {
	var runs atomic.Int32
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", Runner: func(_ context.Context, _ string, args []string, _ RunOptions) (Result, error) {
		if len(args) >= 2 && args[0] == "config" && args[1] == "view" {
			runs.Add(1)
		}
		return Result{Stdout: `{"current-context":"a","contexts":[{"name":"a","context":{"cluster":"c","user":"u","namespace":"apps"}}],"clusters":[{"name":"c","cluster":{"server":"https://a"}}],"users":[{"name":"u","user":{"token":"secret-token"}}]}`}, nil
	}})
	defer b.Close()
	for i := range 3 {
		before := runs.Load()
		v, code, err := b.dispatch(&Request{Ctx: context.Background(), Method: "GET", Route: "/api/contexts"})
		if err != nil || code != 200 {
			t.Fatalf("contexts: %d %v", code, err)
		}
		if n := runs.Load() - before; n != 1 {
			t.Fatalf("call %d ran kubectl config view %d times", i, n)
		}
		raw, _ := json.Marshal(v)
		if !strings.Contains(string(raw), `"name":"a"`) || !strings.Contains(string(raw), `"namespace":"apps"`) || !strings.Contains(string(raw), `"current":"a"`) {
			t.Fatalf("contexts: %s", raw)
		}
		if strings.Contains(string(raw), "secret-token") || strings.Contains(string(raw), "https://a") {
			t.Fatalf("the raw kubeconfig leaked into the list: %s", raw)
		}
	}
}

// kubectl may fail to open a changed kubeconfig at the one moment it is read (still held by its writer on
// Windows, or not yet given back to the user), and the file is already as it will stay: no later change
// brings another reading. The poll tries again until kubectl loads it, or lists would stay on the old
// cluster while kubectl's writes go to the new one.
func TestAChangedKubeconfigThatCouldNotBeReadIsReadAgain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", file)
	var server atomic.Value
	server.Store("https://a")
	var reads atomic.Int32
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", IdentityPoll: time.Hour, Runner: func(context.Context, string, []string, RunOptions) (Result, error) {
		reads.Add(1)
		if server.Load() == "" {
			return Result{Code: 1, Stderr: `error: error loading config file "config": open config: permission denied`}, nil
		}
		return Result{Stdout: fmt.Sprintf(`{"contexts":[{"name":"dev","context":{"cluster":"c"}}],"clusters":[{"name":"c","cluster":{"server":%q}}]}`, server.Load())}, nil
	}})
	defer b.Close()
	ctx := context.Background()
	b.checkIdentities(ctx, true)
	old, moved := b.ServerAt("dev")
	server.Store("")
	if err := os.WriteFile(file, []byte("b, later"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		b.checkIdentities(ctx, false)
	}
	if now, _ := b.ServerAt("dev"); now != old {
		t.Fatalf("a reading that failed changed the server to %q", now)
	}
	if n := reads.Load(); n < 3 || n > 6 {
		t.Fatalf("%d readings in 10 polls of a kubeconfig that cannot be read", n-1)
	}
	server.Store("https://b")
	b.checkIdentities(ctx, false)
	b.checkIdentities(ctx, false)
	select {
	case <-moved:
	default:
		t.Fatal("the kubeconfig can be read again, and the context still stands for the old cluster")
	}
	n := reads.Load()
	for range 5 {
		b.checkIdentities(ctx, false)
	}
	if reads.Load() != n {
		t.Fatal("a kubeconfig that was read is read again without a change")
	}
}

// An open page lets go of the old cluster's objects as soon as its context means another one, before
// the new cluster has answered.
func TestAnOpenPageIsToldThatItsContextMoved(t *testing.T) {
	s := newSwapCluster(t, 0)
	s.h.get("/api/contexts")
	sock := s.h.watch(map[string]string{"context": "swap", "resource": "configmaps", "namespace": "default"})
	_, pos := sock.next(0, lvType("synced"))
	_, pos = sock.next(pos, lvState("live"))
	s.which.Store("b")
	s.b.SetFail("configmaps", 500, 1) // the new cluster does not answer the first time
	s.h.b.checkIdentities(context.Background(), true)
	_, moved := sock.next(pos, lvType("moved"))
	for _, m := range sock.all()[pos : moved-1] {
		if m["type"] != "status" {
			t.Fatalf("%v came before the page was told", m)
		}
	}
	items, _ := sock.next(moved, lvType("items"))
	if got := kobj.StrOf(kobj.ObjOf(kobj.ObjOf(kobj.ListOf(items["items"])[0])["data"])["cluster"]); got != "b" {
		t.Fatalf("the next objects are cluster %s's", got)
	}
}
