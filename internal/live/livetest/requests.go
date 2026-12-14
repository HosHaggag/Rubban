package livetest

import (
	"net/http"
	"strconv"
)

// Recorded is one request the server received.
type Recorded struct {
	N      int    `json:"n"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

const maxRequests = 50000

// RecordedPath lists what the server received: GET /_fakeapi/requests?after=N answers
// {"next": N, "items": [{"n", "method", "path"}]} for every request after N (the newest 50,000 are
// kept). Tests use it to prove which cluster an action reached. It is not a Kubernetes path, and
// requests to it are not recorded.
const RecordedPath = "/_fakeapi/requests"

func (s *Server) serveRecorded(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	s.mu.Lock()
	items := []Recorded{}
	for _, rec := range s.reqLog {
		if rec.N > after {
			items = append(items, rec)
		}
	}
	next := s.reqSeq
	s.mu.Unlock()
	send(w, 200, Object{"next": next, "items": items})
}
