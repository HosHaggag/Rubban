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
	if len(a) != 2 || a["swap"] == "" {
		t.Fatalf("prints %v", a)
	}
	if got := changedContexts(a, contextPrints(doc("https://a", "t1"))); len(got) != 0 {
		t.Fatalf("an unchanged kubeconfig changed %v", got)
	}
	if got := changedContexts(a, contextPrints(doc("https://b", "t1"))); !reflect.DeepEqual(got, []string{"swap"}) {
		t.Fatalf("a new server must change only swap, got %v", got)
	}
	if got := changedContexts(a, contextPrints(doc("https://a", "t2"))); !reflect.DeepEqual(got, []string{"other", "swap"}) {
		t.Fatalf("new credentials change every context using them, got %v", got)
	}
	rotated := doc("https://a", "t1")
	kobj.ObjOf(kobj.ObjOf(kobj.ObjOf(kobj.ListOf(rotated["users"])[0])["user"])["auth-provider"])["config"] = kobj.Obj{"id-token": "new"}
	if got := changedContexts(a, contextPrints(rotated)); len(got) != 0 {
		t.Fatalf("an auth provider refreshing its token is not a new identity, got %v", got)
	}
	if got := changedContexts(a, nil); !reflect.DeepEqual(got, []string{"other", "swap"}) {
		t.Fatalf("an unreadable kubeconfig forgets every context, got %v", got)
	}
	if got := changedContexts(nil, a); !reflect.DeepEqual(got, []string{"other", "swap"}) {
		t.Fatalf("no earlier reading forgets every context, got %v", got)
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
	h     *lvHarness
	mu    sync.Mutex
	made  []*lvProxy
}

func newSwapCluster(t *testing.T, poll time.Duration) *swapCluster {
	s := &swapCluster{a: livetest.New(), b: livetest.New()}
	t.Cleanup(func() { s.a.Close(); s.b.Close() })
	s.which.Store("a")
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
					"clusters":[{"name":"swap-cluster","cluster":{"server":%q}}],"users":[{"name":"swap-user","user":{}}]}`, url())}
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

// A kubeconfig kubectl refuses to load forgets every context; a kubectl that only failed to answer
// (timeout, missing) forgets nothing, so a slow moment does not restart every connection.
func TestCheckIdentitiesForgetsAllOnlyWhenKubectlRefusesTheKubeconfig(t *testing.T) {
	var mode atomic.Value
	mode.Store("ok")
	b := New(Options{DataDir: t.TempDir(), KubectlPath: "test-kubectl", HelmPath: "test-helm", Runner: func(ctx context.Context, _ string, _ []string, _ RunOptions) (Result, error) {
		switch mode.Load() {
		case "broken":
			return Result{Code: 1, Stderr: `error: error loading config file "x": duplicate name "dup-a" in list`}, nil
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
	mode.Store("broken")
	if got := b.checkIdentities(ctx, true); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("an unloadable kubeconfig must forget every context, got %v", got)
	}
	if b.identities.prints == nil {
		t.Fatal("a broken kubeconfig is still a reading, so the poll keeps watching the files")
	}
}
