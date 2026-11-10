package server

// Benchmarks of the /api/watch socket fan-out with 2,000 pods. Run them with
//
//	go test ./internal/server -run '^$' -bench 'Encode|Fanout' -benchmem

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/live/livetest"
)

func benchPodItems(n int) []live.Object {
	items := make([]live.Object, n)
	for i := range items {
		pod := livetest.Pod(fmt.Sprintf("ns-%02d", i%20), fmt.Sprintf("app-%d-7c66c444db-%05d", i%37, i), i)
		meta := pod["metadata"].(map[string]any)
		meta["uid"] = fmt.Sprintf("uid-%05d", i)
		meta["resourceVersion"] = fmt.Sprint(1000 + i)
		pod["apiVersion"] = "v1"
		// Round-trip through JSON so the maps hold json.Number and []any like a decoded API answer.
		data, _ := json.Marshal(pod)
		var decoded map[string]any
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.UseNumber()
		_ = dec.Decode(&decoded)
		items[i] = decoded
	}
	return items
}

// BenchmarkEncodeItemsChunk encodes one {type:'items'} message of 250 pods, the unit of the initial list.
func BenchmarkEncodeItemsChunk(b *testing.B) {
	part := benchPodItems(watchChunk)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		data, err := encodeMessage(kobj.Obj{"type": "items", "items": part})
		if err != nil {
			b.Fatal(err)
		}
		if i == 0 {
			b.SetBytes(int64(len(data)))
		}
	}
}

// BenchmarkEncodeChanges encodes one coalesced {type:'changes'} message of 10 upserts.
func BenchmarkEncodeChanges(b *testing.B) {
	part := benchPodItems(10)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := encodeMessage(kobj.Obj{"type": "changes", "upserts": part, "deletes": []string{}}); err != nil {
			b.Fatal(err)
		}
	}
}

// benchSockets opens n watch sessions over real websockets whose far ends read and discard.
func benchSockets(b *testing.B, n int) ([]*watchSession, func()) {
	b.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		conn.SetReadLimit(64 << 20)
		for {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	sessions := make([]*watchSession, n)
	for i := range sessions {
		conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			b.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		s := &watchSession{conn: conn, ctx: ctx, cancel: cancel, notify: make(chan struct{}, 1)}
		go s.writer()
		sessions[i] = s
	}
	return sessions, func() {
		for _, s := range sessions {
			s.cancel()
			_ = s.conn.CloseNow()
		}
		srv.Close()
	}
}

func drained(s *watchSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue) == 0
}

func waitDrained(b *testing.B, sessions []*watchSession) {
	b.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for _, s := range sessions {
		for !drained(s) {
			if time.Now().After(deadline) {
				b.Fatal("socket did not drain")
			}
			time.Sleep(200 * time.Microsecond)
		}
	}
}

// BenchmarkResetFanout3 delivers a 2,000-pod snapshot to three open sockets (three views of the
// same feed), encoded and written: the cost of opening the pods page in three tabs.
func BenchmarkResetFanout3(b *testing.B) {
	items := benchPodItems(2000)
	sessions, stop := benchSockets(b, 3)
	defer stop()
	backend := &Backend{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, s := range sessions {
			watchListener{s: s, b: backend, context: "ctx"}.Reset(items, "1")
		}
		waitDrained(b, sessions)
	}
}

// BenchmarkChangesFanout3 delivers one coalesced batch of 50 modified pods to three sockets.
func BenchmarkChangesFanout3(b *testing.B) {
	upserts := benchPodItems(50)
	sessions, stop := benchSockets(b, 3)
	defer stop()
	backend := &Backend{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, s := range sessions {
			watchListener{s: s, b: backend, context: "ctx"}.Changes(upserts, nil)
		}
		waitDrained(b, sessions)
	}
}
