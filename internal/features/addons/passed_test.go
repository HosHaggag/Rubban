package addons

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// Two consoles have no sign-in and take commands on the port of their pages: a SeaweedFS master grows,
// compacts and deletes volumes, by GET too, and a Prometheus quits, deletes series and takes samples.
// Of those the browser must not reach any, whatever a page or a link asks for.
func TestAConsoleWithoutASignInPassesOnOnlyWhatTheCatalogLists(t *testing.T) {
	api := cluster(t)
	addService(api, svc("files", "headless store-master", nil, labels{"app": "store"}, "swfs-master:9333"))
	addService(api, svc("monitoring", "prometheus-k8s", nil, labels{"app": "prometheus"}, "web:9090"))
	f := servertest.NewLive(t, api, nil)
	var mu sync.Mutex
	var reached []string
	product := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		reached = append(reached, r.Method+" "+r.URL.Path)
	}))
	defer product.Close()
	forwards.UseSpawner(f.B, func(_ string, _, _ []string, hooks server.ChildHooks) (server.ChildProc, error) {
		time.AfterFunc(5*time.Millisecond, func() {
			hooks.Output(fmt.Sprintf("Forwarding from 127.0.0.1:%d -> 1\n", product.Listener.Addr().(*net.TCPAddr).Port))
		})
		return &tunnel{hooks: hooks}, nil
	})
	for _, c := range []struct {
		addon, console, namespace, service string
		passed, refused                    []string
	}{
		{"seaweedfs", "master", "files", "store-master",
			[]string{"GET /", "HEAD /", "GET /ui/index.html", "GET /seaweedfsstatic/bootstrap/3.3.1/css/bootstrap.min.css", "GET /cluster/status", "GET /dir/status", "GET /vol/status"},
			[]string{"GET /vol/grow", "GET /vol/vacuum", "GET /col/delete", "GET /submit", "POST /submit", "POST /", "GET /dir/assign", "GET /dir/status/x", "GET /ui/../vol/grow", "GET //vol/grow", "GET /3,01637037d6"}},
		{"prometheus-operator", "prometheus", "monitoring", "prometheus-k8s",
			[]string{"GET /", "GET /query", "GET /assets/index.js", "POST /api/v1/query", "GET /api/v1/query_range", "POST /api/v1/labels", "POST /api/v1/series", "GET /api/v1/label/job/values", "GET /api/v1/status/config", "GET /api/v1/targets"},
			[]string{"POST /-/quit", "PUT /-/quit", "POST /-/reload", "POST /api/v1/admin/tsdb/delete_series", "PUT /api/v1/admin/tsdb/snapshot", "POST /api/v1/write", "POST /api/v1/otlp/v1/metrics", "GET /debug/pprof/", "GET /assets/../-/quit"}},
	} {
		opened := f.Post("/api/addons/console/open", map[string]any{"context": "dev", "addon": c.addon, "console": c.console, "namespace": c.namespace, "service": c.service})
		if opened.Status != 200 {
			t.Fatalf("%s: %d %s", c.console, opened.Status, opened.Raw)
		}
		for i, line := range append(slices.Clone(c.passed), c.refused...) {
			method, path, _ := strings.Cut(line, " ")
			mu.Lock()
			reached = nil
			mu.Unlock()
			request, err := http.NewRequest(method, opened.Value["origin"].(string)+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			answer, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = answer.Body.Close()
			mu.Lock()
			if pass := i < len(c.passed); pass && (answer.StatusCode != 200 || !slices.Equal(reached, []string{line})) {
				t.Errorf("%s: %s answers %d and %q reached it", c.console, line, answer.StatusCode, reached)
			} else if !pass && (answer.StatusCode != 403 || len(reached) != 0) {
				t.Errorf("%s: %s answers %d and %q reached it, want a refusal", c.console, line, answer.StatusCode, reached)
			}
			mu.Unlock()
		}
	}
}
