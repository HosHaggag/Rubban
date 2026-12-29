package volumes

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// summary is a kubelet /stats/summary with the parts this package reads: one pod per claim.
func summary(volumes ...map[string]any) map[string]any {
	var pods []any
	for _, v := range volumes {
		pods = append(pods, map[string]any{"podRef": map[string]any{"name": "p", "namespace": "db"}, "volume": []any{v}})
	}
	// A projected token volume has no pvcRef and must be ignored.
	pods = append(pods, map[string]any{"podRef": map[string]any{"name": "q", "namespace": "db"}, "volume": []any{map[string]any{"name": "kube-api-access-x2v7k", "usedBytes": 4096.0}}})
	return map[string]any{"node": map[string]any{"nodeName": "n"}, "pods": pods}
}

func claim(namespace, name string, used, capacity, inodesUsed, inodes float64) map[string]any {
	return map[string]any{"time": "2026-12-14T22:00:00Z", "name": "data", "pvcRef": map[string]any{"name": name, "namespace": namespace},
		"usedBytes": used, "capacityBytes": capacity, "availableBytes": capacity - used, "inodesUsed": inodesUsed, "inodes": inodes, "inodesFree": inodes - inodesUsed}
}

type cluster struct {
	mu        sync.Mutex
	summaries map[string]server.Result
	reads     map[string]int
	nodes     []string // the cluster's nodes; n1 and n2 when empty
}

func (c *cluster) handler(args []string, _ server.RunOptions) server.Result {
	raw := servertest.RawPath(args)
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw == "/api/v1/nodes" {
		nodes := c.nodes
		if len(nodes) == 0 {
			nodes = []string{"n1", "n2"}
		}
		var items []any
		for _, n := range nodes {
			items = append(items, map[string]any{"metadata": map[string]any{"name": n}})
		}
		return servertest.Out(map[string]any{"items": items}, 0)
	}
	for node, res := range c.summaries {
		if raw == "/api/v1/nodes/"+node+"/proxy/stats/summary" {
			c.reads[node]++
			return res
		}
	}
	return servertest.Fail("unexpected " + strings.Join(args, " "))
}

func TestVolumeUsageComesFromEachNodesKubeletSummary(t *testing.T) {
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{
		"n1": servertest.Out(summary(claim("db", "data-db-0", 41e9, 50e9, 1000, 3e6)), 0),
		"n2": servertest.Out(summary(claim("db", "data-db-1", 10e9, 50e9, 99e3, 1e5), claim("db", "data-db-0", 40e9, 50e9, 900, 3e6)), 0),
	}}
	f := servertest.NewArgs(t, c.handler)
	res := f.Get("/api/volumes?context=dev")
	if res.Status != 200 || res.Value["permitted"] != true {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	items := res.Value["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items %s", res.Raw)
	}
	first := items[0].(map[string]any)
	// data-db-0 is mounted on both nodes (ReadWriteMany): the fuller reading wins.
	if first["name"] != "data-db-0" || first["usedBytes"] != 41e9 || first["capacityBytes"] != 50e9 || first["node"] != "n1" || first["inodes"] != 3e6 {
		t.Fatalf("first %v", first)
	}
	if second := items[1].(map[string]any); second["name"] != "data-db-1" || second["inodesUsed"] != 99e3 {
		t.Fatalf("second %v", second)
	}
	if !servertest.HasArg(f.Last().Args, "--request-timeout=8s") {
		t.Fatalf("no timeout on the summary read: %v", f.Last().Args)
	}
}

// A full volume has 0 bytes available, which is not the same as a kubelet that does not say.
func TestAFullVolumeIsToldFromOneWithoutAnAvailableFigure(t *testing.T) {
	full, silent := claim("db", "full", 47e9, 50e9, 1, 10), claim("db", "silent", 47e9, 50e9, 1, 10)
	full["availableBytes"] = 0
	delete(silent, "availableBytes")
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{"n1": servertest.Out(summary(full, silent), 0), "n2": servertest.Out(summary(), 0)}}
	items := servertest.NewArgs(t, c.handler).Get("/api/volumes?context=dev").Value["items"].([]any)
	if got, told := items[0].(map[string]any)["availableBytes"]; !told || got != 0.0 {
		t.Errorf("full: available %v, told %v", got, told)
	}
	if got, told := items[1].(map[string]any)["availableBytes"]; told {
		t.Errorf("silent: available %v", got)
	}
}

func TestANodesSummaryIsReadAtMostOnceAMinute(t *testing.T) {
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{"n1": servertest.Out(summary(), 0), "n2": servertest.Out(summary(), 0)}}
	f := servertest.NewArgs(t, c.handler)
	clock := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	stateOf(f.B).now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		f.Get("/api/volumes?context=dev")
	}
	if c.reads["n1"] != 1 || c.reads["n2"] != 1 {
		t.Fatalf("reads %v", c.reads)
	}
	clock = clock.Add(61 * time.Second)
	f.Get("/api/volumes?context=dev")
	if c.reads["n1"] != 2 {
		t.Fatalf("after a minute %v", c.reads)
	}
	// Another context has its own cache.
	f.Get("/api/volumes?context=prod")
	if c.reads["n1"] != 3 {
		t.Fatalf("other context %v", c.reads)
	}
}

func TestVolumeUsageIsQuietWhenNodesProxyIsDenied(t *testing.T) {
	denied := servertest.Fail(`Error from server (Forbidden): nodes "n1" is forbidden: User "dev@example.com" cannot get resource "nodes/proxy" in API group "" at the cluster scope`)
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{"n1": denied, "n2": denied}}
	f := servertest.NewArgs(t, c.handler)
	res := f.Get("/api/volumes?context=dev")
	if res.Status != 200 || res.Value["permitted"] != false || len(res.Value["items"].([]any)) != 0 || !strings.Contains(res.Value["message"].(string), "nodes/proxy") {
		t.Fatalf("%d %s", res.Status, res.Raw)
	}
	if w := res.Value["warnings"].([]any); len(w) != 0 {
		t.Fatalf("a refusal is not a warning: %v", w)
	}
}

func TestOneBrokenKubeletIsAWarningAndTheOthersStillCount(t *testing.T) {
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{
		"n1": servertest.Out(summary(claim("db", "data-db-0", 1e9, 50e9, 1, 10)), 0),
		"n2": servertest.Fail("Error from server (ServiceUnavailable): the server is currently unable to handle the request"),
	}}
	f := servertest.NewArgs(t, c.handler)
	res := f.Get("/api/volumes?context=dev")
	if res.Value["permitted"] != true || len(res.Value["items"].([]any)) != 1 || res.Value["failedNodes"] != 1.0 || !strings.HasPrefix(res.Value["warnings"].([]any)[0].(string), "n2: ") {
		t.Fatalf("%s", res.Raw)
	}
}

// A cluster whose nodes come and go (autoscaling, spot nodes) must not leave one cache entry behind
// for every node it ever had.
func TestTheCacheForgetsNodesThatLeft(t *testing.T) {
	c := &cluster{reads: map[string]int{}, summaries: map[string]server.Result{}}
	for i := 0; i < 30; i++ {
		c.summaries[fmt.Sprintf("spot-%d", i)] = servertest.Out(summary(), 0)
	}
	f := servertest.NewArgs(t, c.handler)
	clock := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	stateOf(f.B).now = func() time.Time { return clock }
	for i := 0; i < 28; i++ {
		c.mu.Lock()
		c.nodes = []string{fmt.Sprintf("spot-%d", i), fmt.Sprintf("spot-%d", i+1), fmt.Sprintf("spot-%d", i+2)}
		c.mu.Unlock()
		if res := f.Get("/api/volumes?context=dev"); res.Value["nodes"] != 3.0 {
			t.Fatalf("%s", res.Raw)
		}
		f.Get("/api/volumes?context=prod")
		clock = clock.Add(2 * time.Minute)
	}
	s := stateOf(f.B)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.nodes) != 6 {
		t.Fatalf("the cache holds %d node entries for two contexts of three nodes each", len(s.nodes))
	}
}
