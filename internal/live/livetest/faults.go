package livetest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// FaultsPath controls injected faults, to see how a client behaves when the API server misbehaves:
//
//	POST /_fakeapi/faults?status=503&for=20s               every request answers 503 for 20 s
//	POST /_fakeapi/faults?status=429&retry-after=5&for=15s with Retry-After: 5 (also for 503)
//	POST /_fakeapi/faults?status=500&resource=pods&watch=1 only watches of pods (resource and watch are optional)
//	POST /_fakeapi/faults?status=401                       401 Unauthorized (403 Forbidden likewise); for defaults to 30 s
//	POST /_fakeapi/faults?drop=1                           ends every open watch stream now
//	POST /_fakeapi/faults?gone=1&for=5s                    drops the watches; watches started in the next 5 s get ERROR 410 Expired
//	POST /_fakeapi/faults?slow=8s&for=60s                  list responses dribble their body over 8 s
//	POST /_fakeapi/faults?cut=1                            the next list response stops half way and the connection closes
//	POST /_fakeapi/faults?sessions=1                       ends every open exec, attach and port-forward connection
//	POST /_fakeapi/faults?clear=1                          everything off
//	GET  /_fakeapi/faults                                  what is active
//
// Requests to /_fakeapi/ themselves are never faulted.
const FaultsPath = "/_fakeapi/faults"

type faults struct {
	status     int
	retryAfter int
	resource   string
	watchOnly  bool
	until      time.Time // status fault
	goneUntil  time.Time
	slow       time.Duration
	slowUntil  time.Time
	cutNext    bool
}

func (s *Server) serveFaults(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		lasting := 30 * time.Second
		if v := q.Get("for"); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 || d > time.Hour {
				send(w, 400, status(400, "BadRequest", "for: a duration such as 20s, at most 1h"))
				return
			}
			lasting = d
		}
		now := time.Now()
		drop, cutSessions := false, false
		s.mu.Lock()
		f := &s.faults
		switch {
		case q.Get("clear") != "":
			*f = faults{}
		case q.Get("status") != "":
			code, err := strconv.Atoi(q.Get("status"))
			if err != nil || code < 400 || code > 599 {
				s.mu.Unlock()
				send(w, 400, status(400, "BadRequest", "status: an HTTP error status, 400 to 599"))
				return
			}
			f.status, f.resource, f.watchOnly, f.until = code, q.Get("resource"), q.Get("watch") != "", now.Add(lasting)
			f.retryAfter, _ = strconv.Atoi(q.Get("retry-after"))
		case q.Get("drop") != "":
			drop = true
		case q.Get("gone") != "":
			f.goneUntil, drop = now.Add(lasting), true
		case q.Get("slow") != "":
			d, err := time.ParseDuration(q.Get("slow"))
			if err != nil || d <= 0 || d > 5*time.Minute {
				s.mu.Unlock()
				send(w, 400, status(400, "BadRequest", "slow: a duration such as 8s, at most 5m"))
				return
			}
			f.slow, f.slowUntil = d, now.Add(lasting)
		case q.Get("cut") != "":
			f.cutNext = true
		case q.Get("sessions") != "":
			cutSessions = true
		default:
			s.mu.Unlock()
			send(w, 400, status(400, "BadRequest", "name a fault: status, drop, gone, slow, cut, sessions or clear"))
			return
		}
		s.mu.Unlock()
		if drop {
			s.DropWatches()
		}
		if cutSessions {
			s.CutSessions()
		}
	}
	s.mu.Lock()
	f := s.faults
	s.mu.Unlock()
	now := time.Now()
	active := Object{}
	if f.status != 0 && now.Before(f.until) {
		active["status"] = Object{"code": f.status, "resource": f.resource, "watchOnly": f.watchOnly, "retryAfter": f.retryAfter, "until": f.until.UTC().Format(time.RFC3339)}
	}
	if now.Before(f.goneUntil) {
		active["gone"] = f.goneUntil.UTC().Format(time.RFC3339)
	}
	if f.slow > 0 && now.Before(f.slowUntil) {
		active["slow"] = f.slow.String()
	}
	if f.cutNext {
		active["cut"] = true
	}
	send(w, 200, active)
}

// injectedStatus answers the request with the active status fault, if one applies. plural and watch
// describe the request ("" for discovery and other non-resource paths).
func (s *Server) injectedStatus(w http.ResponseWriter, plural string, watch bool) bool {
	s.mu.Lock()
	f := s.faults
	s.mu.Unlock()
	if f.status == 0 || !time.Now().Before(f.until) || (f.resource != "" && f.resource != plural) || (f.watchOnly && !watch) {
		return false
	}
	reasons := map[int]string{401: "Unauthorized", 403: "Forbidden", 429: "TooManyRequests", 500: "InternalError", 503: "ServiceUnavailable"}
	messages := map[int]string{401: "Unauthorized", 403: fmt.Sprintf("%s is forbidden: User \"tester\" cannot list resource \"%s\"", plural, plural),
		429: "Too many requests, please try again later.", 500: "Internal error occurred: etcdserver: request timed out", 503: "the server is currently unable to handle the request"}
	if f.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(f.retryAfter))
	}
	reason, message := reasons[f.status], messages[f.status]
	if reason == "" {
		reason, message = http.StatusText(f.status), http.StatusText(f.status)
	}
	send(w, f.status, Object{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": f.status, "reason": reason, "message": message})
	return true
}

// sendList writes a list answer, honouring the slow and cut faults.
func (s *Server) sendList(w http.ResponseWriter, body Object) {
	s.mu.Lock()
	f := s.faults
	cut := f.cutNext
	s.faults.cutNext = false
	s.mu.Unlock()
	slow := f.slow > 0 && time.Now().Before(f.slowUntil)
	if !cut && !slow {
		send(w, 200, body)
		return
	}
	data, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	if cut {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(200)
		_, _ = w.Write(data[:len(data)/2])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler) // closes the connection half way through the body
	}
	w.WriteHeader(200)
	const parts = 8
	step := (len(data) + parts - 1) / parts
	for i := 0; i < len(data); i += step {
		end := min(i+step, len(data))
		_, _ = w.Write(data[i:end])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		if end < len(data) {
			time.Sleep(f.slow / parts)
		}
	}
}

func isControlPath(path string) bool { return strings.HasPrefix(path, "/_fakeapi/") }
