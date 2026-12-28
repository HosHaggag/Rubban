package server

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func withBodyDeadline(t *testing.T, d time.Duration) {
	t.Helper()
	old := bodyDeadline
	bodyDeadline = d
	t.Cleanup(func() { bodyDeadline = old })
}

// A big cluster can take longer to answer than a request may take to send its body: the answer
// still arrives, for a read as for a write.
func TestASlowClusterIsNotCutOffByTheBodyDeadline(t *testing.T) {
	withBodyDeadline(t, 50*time.Millisecond)
	f := newFixture(t, func([]string, RunOptions) Result {
		time.Sleep(250 * time.Millisecond)
		return out(map[string]any{"items": []any{map[string]any{"metadata": map[string]any{"name": "web"}}}}, 0)
	})
	if r := f.get("/api/resources?context=test&namespace=shop&resource=configmaps"); r.Status != 200 || r.Value["items"] == nil {
		t.Fatalf("slow read: %d %q", r.Status, r.Raw)
	}
	if r := f.post("/api/contexts/recheck", map[string]any{"context": "test"}); r.Status != 200 {
		t.Fatalf("slow write: %d %q", r.Status, r.Raw)
	}
}

func TestABodyThatNeverArrivesIsStillCutOff(t *testing.T) {
	withBodyDeadline(t, 100*time.Millisecond)
	f := newFixture(t, nil)
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", f.conn.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "POST /api/contexts/recheck HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nX-Rubban-Token: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{", f.conn.Port, f.conn.Token)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("the request was still waiting for its body: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 400 {
		t.Fatalf("answered %d", res.StatusCode)
	}
}
