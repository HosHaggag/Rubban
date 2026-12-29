package search

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

// indexCluster is a cluster whose lists answer when the test says so.
type indexCluster struct {
	server.Cluster // only ListObjects is called
	mu             sync.Mutex
	lists          map[string][]server.ListOptions // per resource, one per list
	contexts       []context.Context
	started        chan struct{} // one value per list that began
	answer         chan struct{} // closed: lists answer; nil: at once
	watched        map[string]kobj.Obj
}

func (c *indexCluster) HasArgoCD(context.Context, string) bool { return false }

func (c *indexCluster) Watched(_ context.Context, _, resource string) (kobj.Obj, bool) {
	list, ok := c.watched[resource]
	return list, ok
}

func (c *indexCluster) ListObjects(ctx context.Context, _, resource, _ string, o server.ListOptions) (kobj.Obj, error) {
	c.mu.Lock()
	if c.lists == nil {
		c.lists = map[string][]server.ListOptions{}
	}
	c.lists[resource] = append(c.lists[resource], o)
	c.contexts = append(c.contexts, ctx)
	c.mu.Unlock()
	if c.started != nil {
		c.started <- struct{}{}
	}
	if c.answer != nil {
		select {
		case <-c.answer:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return kobj.Obj{"items": []any{item("payments-"+resource, "shop", nil, nil)}}, nil
}

func (c *indexCluster) listed(resource string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lists[resource])
}

func searchFor(ctx context.Context, c *indexCluster, text string) (any, error) {
	v, _, err := routeSearch(c, &server.Request{Ctx: ctx, Method: "GET", Route: "/api/search", Query: map[string]string{"context": "dev", "q": text}})
	return v, err
}

var pods = searchKind{"pods", "Pod"}

// Each key drops the search before it. The list that search began goes on, and the next search waits for
// the same one: starting over at every key, the first results came only after the typing stopped.
func TestAListGoesOnWhenTheSearchThatBeganItIsDropped(t *testing.T) {
	c := &indexCluster{started: make(chan struct{}, 1), answer: make(chan struct{})}
	first, drop := context.WithCancel(context.Background())
	dropped := make(chan error, 1)
	go func() { _, err := indexOf(c, first, "dev", pods); dropped <- err }()
	<-c.started
	drop()
	select {
	case err := <-dropped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the dropped search answered %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the dropped search still waits for the list")
	}
	if err := c.contexts[0].Err(); err != nil {
		t.Fatalf("the list ended with the search: %v", err)
	}
	next := make(chan []searchEntry, 1)
	go func() { entries, _ := indexOf(c, context.Background(), "dev", pods); next <- entries }()
	time.Sleep(20 * time.Millisecond)
	close(c.answer)
	select {
	case entries := <-next:
		if len(entries) != 1 || entries[0].Name != "payments-pods" {
			t.Fatalf("entries %v", entries)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the next search got nothing")
	}
	if n := c.listed("pods"); n != 1 {
		t.Fatalf("pods listed %d times", n)
	}
}

func TestADroppedSearchBeginsNoMoreLists(t *testing.T) {
	c := &indexCluster{}
	ctx, drop := context.WithCancel(context.Background())
	drop()
	if _, err := searchFor(ctx, c, "payments"); err == nil {
		t.Fatal("a dropped search answered")
	}
	if len(c.contexts) != 0 {
		t.Fatalf("%d lists began for a search nobody waits for", len(c.contexts))
	}
}

// What a watch of the live layer holds is not listed again, and what is searched by name only is listed
// without the objects.
func TestTheIndexReadsWatchesAndNamesOnly(t *testing.T) {
	c := &indexCluster{watched: map[string]kobj.Obj{"pods": {"items": []any{item("payments-watched", "shop", nil, map[string]any{"status": map[string]any{"phase": "Running"}})}}}}
	v, err := searchFor(context.Background(), c, "payments-watched")
	if err != nil {
		t.Fatal(err)
	}
	found := v.(kobj.Obj)["results"].([]searchEntry)
	if len(found) != 1 || found[0].Status != "Running" || c.listed("pods") != 0 {
		t.Fatalf("found %v, pods listed %d times", found, c.listed("pods"))
	}
	for resource, lists := range c.lists {
		if names := resource == "configmaps" || resource == "secrets"; len(lists) != 1 || lists[0].MetadataOnly != names {
			t.Errorf("%s: lists %+v, by name only: %v", resource, lists, names)
		}
	}
}
