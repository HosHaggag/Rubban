package livetest

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestTheServerRecordsWhatItReceives(t *testing.T) {
	s := New()
	defer s.Close()
	_, first := getJSON(t, s, RecordedPath)
	start := int(first["next"].(float64))
	getJSON(t, s, "/api/v1/namespaces/default/configmaps?limit=5")
	do(t, s, "DELETE", "/api/v1/namespaces/default/configmaps/nope", "", "")
	_, rec := getJSON(t, s, RecordedPath+"?after="+itoa(start))
	items := rec["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("recorded %v", items)
	}
	a, b := items[0].(Object), items[1].(Object)
	if a["method"] != http.MethodGet || !strings.HasSuffix(a["path"].(string), "configmaps?limit=5") || b["method"] != http.MethodDelete || !strings.HasSuffix(b["path"].(string), "/nope") {
		t.Fatalf("recorded %v %v", a, b)
	}
	// The log endpoint itself is not recorded.
	if _, again := getJSON(t, s, RecordedPath+"?after="+itoa(int(rec["next"].(float64)))); len(again["items"].([]any)) != 0 {
		t.Fatalf("the log recorded itself: %v", again["items"])
	}
}

func TestTheRequestLogStaysBounded(t *testing.T) {
	s := New()
	defer s.Close()
	for i := 0; i < maxRequests+10; i++ {
		s.mu.Lock()
		s.reqSeq++
		s.requests = append(s.requests, "x")
		s.reqLog = append(s.reqLog, Recorded{N: s.reqSeq})
		s.mu.Unlock()
	}
	getJSON(t, s, "/api")
	s.mu.Lock()
	n := len(s.reqLog)
	s.mu.Unlock()
	if n > maxRequests {
		t.Fatalf("log holds %d", n)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
