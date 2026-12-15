package livetest

import (
	"bufio"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFaultsEndpoint(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 10, 2)
	post := func(q string) int {
		res, err := http.Post(s.BaseURL()+FaultsPath+"?"+q, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	get := func(path string) *http.Response {
		res, err := http.Get(s.BaseURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if post("status=503&retry-after=5&for=1h") != 200 {
		t.Fatal("setting a status fault failed")
	}
	res := get("/api/v1/pods")
	res.Body.Close()
	if res.StatusCode != 503 || res.Header.Get("Retry-After") != "5" {
		t.Fatalf("pods during 503 = %d Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	if res := get(RecordedPath); res.StatusCode != 200 {
		t.Fatalf("the request log is faulted too: %d", res.StatusCode)
	}
	before := len(s.Requests())
	get(FaultsPath).Body.Close()
	if len(s.Requests()) != before {
		t.Fatal("fault control requests are recorded")
	}
	post("clear=1")
	if res := get("/api/v1/pods"); res.StatusCode != 200 {
		t.Fatalf("pods after clear = %d", res.StatusCode)
	}
	// Only watches of one resource.
	post("status=500&resource=pods&watch=1")
	if res := get("/api/v1/pods"); res.StatusCode != 200 {
		t.Fatalf("a pods list during a watch-only fault = %d", res.StatusCode)
	}
	if res := get("/api/v1/pods?watch=1"); res.StatusCode != 500 {
		t.Fatalf("a pods watch = %d, want 500", res.StatusCode)
	}
	if res := get("/api/v1/configmaps?watch=1&timeoutSeconds=1"); res.StatusCode != 200 {
		t.Fatalf("another resource's watch = %d", res.StatusCode)
	}
	post("clear=1")
	// Gone: watches started now answer ERROR 410.
	post("gone=1&for=1h")
	res = get("/api/v1/pods?watch=1&resourceVersion=1")
	line, _ := bufio.NewReader(res.Body).ReadString('\n')
	res.Body.Close()
	if !strings.Contains(line, `"ERROR"`) || !strings.Contains(line, "410") {
		t.Fatalf("watch during gone = %q", line)
	}
	post("clear=1")
	// Cut: the next list stops half way.
	post("cut=1")
	res = get("/api/v1/pods")
	_, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err == nil {
		t.Fatal("a cut list was read to the end")
	}
	if res := get("/api/v1/pods"); res.StatusCode != 200 {
		t.Fatalf("the list after the cut one = %d", res.StatusCode)
	}
	// Slow: the body arrives over the duration.
	post("slow=400ms&for=1h")
	start := time.Now()
	res = get("/api/v1/pods")
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if took := time.Since(start); took < 300*time.Millisecond {
		t.Fatalf("a slow list took %v", took)
	}
	if post("status=200") != 400 || post("for=forever&status=500") != 400 || post("nothing=1") != 400 {
		t.Fatal("bad fault requests are not refused")
	}
}
