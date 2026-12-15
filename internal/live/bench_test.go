package live

// Benchmarks of the live layer under a 2,000-pod load. Run them with
//
//	go test ./internal/live -run '^$' -bench . -benchmem
//
// and profile with -cpuprofile / -memprofile. docs/perf.md explains how to read the numbers.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/live/livetest"
)

const benchPods = 2000

var podTarget = Resource{Name: "pods", Kind: "Pod", Namespaced: true, Version: "v1", Verbs: []string{"get", "list", "watch"}}

// podEvents returns n ADDED watch events as JSON lines, the shape the API server streams.
func podEvents(n int, typ string) [][]byte {
	lines := make([][]byte, n)
	for i := 0; i < n; i++ {
		pod := livetest.Pod(fmt.Sprintf("ns-%02d", i%20), fmt.Sprintf("app-%d-7c66c444db-%05d", i%37, i), i)
		meta := pod["metadata"].(map[string]any)
		meta["uid"] = fmt.Sprintf("uid-%05d", i)
		meta["resourceVersion"] = fmt.Sprint(1000 + i)
		meta["managedFields"] = []any{map[string]any{"manager": "kubelet", "operation": "Update"}}
		pod["apiVersion"] = "v1"
		line, err := json.Marshal(map[string]any{"type": typ, "object": pod})
		if err != nil {
			panic(err)
		}
		lines[i] = line
	}
	return lines
}

func benchWatch() *ResourceWatch {
	return newResourceWatch(context.Background(), "k", "ctx", podTarget, "", nil, nil, nil, timings{Flush: time.Hour}.withDefaults(), nil)
}

// BenchmarkDecodeEvent is the JSON decode of one watch event line (a realistic pod).
func BenchmarkDecodeEvent(b *testing.B) {
	lines := podEvents(256, "MODIFIED")
	b.ReportAllocs()
	b.SetBytes(int64(len(lines[0])))
	for i := 0; i < b.N; i++ {
		if _, ok := decodeJSON(lines[i%len(lines)]); !ok {
			b.Fatal("decode failed")
		}
	}
}

// BenchmarkHandleEvent is decode plus apply of one MODIFIED event against a 2,000-pod watch.
func BenchmarkHandleEvent(b *testing.B) {
	w := benchWatch()
	for _, line := range podEvents(benchPods, "ADDED") {
		v, _ := decodeJSON(line)
		if err := w.handleEvent(objOf(v)); err != nil {
			b.Fatal(err)
		}
	}
	w.flush()
	lines := podEvents(benchPods, "MODIFIED")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, _ := decodeJSON(lines[i%len(lines)])
		if err := w.handleEvent(objOf(v)); err != nil {
			b.Fatal(err)
		}
		if i%64 == 63 {
			w.flush()
		}
	}
}

// BenchmarkSanitize copies one pod without managedFields.
func BenchmarkSanitize(b *testing.B) {
	v, _ := decodeJSON(podEvents(1, "ADDED")[0])
	object := objOf(objOf(v)["object"])
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Sanitize(object, false)
	}
}

type countingListener struct {
	mu      sync.Mutex
	resets  int
	changes int
	items   int
	synced  chan struct{}
	once    sync.Once
}

func (l *countingListener) Status(Status) {}
func (l *countingListener) Reset(items []Object, _ string) {
	l.mu.Lock()
	l.resets++
	l.items = len(items)
	l.mu.Unlock()
	l.once.Do(func() { close(l.synced) })
}
func (l *countingListener) Changes(upserts []Object, deletes []string) {
	l.mu.Lock()
	l.changes++
	l.items += len(upserts) - len(deletes)
	l.mu.Unlock()
}
func (l *countingListener) Fatal(error) {}

// BenchmarkFlush delivers a coalesced batch of 50 upserts to one subscriber.
func BenchmarkFlush(b *testing.B) {
	w := benchWatch()
	w.listeners[&listenerEntry{l: &countingListener{synced: make(chan struct{})}}] = struct{}{}
	events := make([]Object, 50)
	for i, line := range podEvents(50, "MODIFIED") {
		v, _ := decodeJSON(line)
		events[i] = objOf(v)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, e := range events {
			_ = w.handleEvent(e)
		}
		w.flush()
	}
}

// BenchmarkSnapshot is a complete LIST of 2,000 pods (four pages of 500) through the HTTP
// transport, sanitised and delivered as one Reset: what a user waits for when a pods view opens.
func BenchmarkSnapshot(b *testing.B) {
	api := livetest.New()
	defer api.Close()
	api.SetPageSize(500)
	livetest.SeedPods(api, benchPods, 20)
	starter := StarterFunc(func(ctx context.Context, kubeContext string) (Proxy, error) {
		return &benchProxy{url: api.BaseURL(), done: make(chan struct{})}, nil
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l := New(Config{Starter: starter, FlushInterval: 20 * time.Millisecond})
		listener := &countingListener{synced: make(chan struct{})}
		unsubscribe, err := l.Watch(context.Background(), "ctx", "pods", "*", listener, WatchOptions{})
		if err != nil {
			b.Fatal(err)
		}
		select {
		case <-listener.synced:
		case <-time.After(30 * time.Second):
			b.Fatal("no snapshot")
		}
		if listener.items != benchPods {
			b.Fatalf("snapshot has %d items", listener.items)
		}
		unsubscribe()
		l.Close()
	}
}

type benchProxy struct {
	url  string
	done chan struct{}
}

func (p *benchProxy) BaseURL() string       { return p.url }
func (p *benchProxy) Stop()                 {}
func (p *benchProxy) Done() <-chan struct{} { return p.done }
