package livetest

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var (
	podProxyRE = regexp.MustCompile(`^/api/v1/namespaces/([^/]+)/pods/([^/:]+)(?::([^/]+))?/proxy(/.*)?$`)
	statusRE   = regexp.MustCompile(`^(/apis/[^/]+/[^/]+)/(?:namespaces/([^/]+)/)?([a-z0-9]+)/([^/]+)/status$`)
)

// servePodProxy answers GET …/pods/<pod>:<port>/proxy/<path>, the way to a pod's own HTTP server through
// the API server, with what ServePod put behind the port: 404 without such a handler, 403 while pods or
// pods/proxy are forbidden.
func (s *Server) servePodProxy(w http.ResponseWriter, r *http.Request, namespace, pod, port, path string) {
	s.mu.Lock()
	denied := s.forbidden["pods"] || s.forbidden["pods/proxy"]
	s.mu.Unlock()
	if denied {
		send(w, 403, status(403, "Forbidden", fmt.Sprintf("pods %q is forbidden: User \"tester\" cannot get resource \"pods/proxy\" in API group \"\" in the namespace %q", pod, namespace)))
		return
	}
	number, _ := strconv.Atoi(port)
	h := s.podHandler(namespace, pod, number)
	if h == nil {
		send(w, 404, status(404, "NotFound", fmt.Sprintf("nothing answers on port %s of pod %q", port, pod)))
		return
	}
	inner := r.Clone(r.Context())
	if inner.URL.Path, inner.URL.RawPath = path, ""; path == "" {
		inner.URL.Path = "/"
	}
	h.ServeHTTP(w, inner)
}

// serveStatus answers the status subresource of a registered kind: GET the object, PUT or PATCH (merge)
// its status and nothing else of it. Like the API server it refuses a write that carries another
// resourceVersion than the object has now. It reports false for a kind that is not registered.
func (s *Server) serveStatus(w http.ResponseWriter, r *http.Request, prefix, namespace, plural, name string) bool {
	s.mu.Lock()
	kind, ok := s.extra[plural]
	denied := s.forbidden[plural] || s.forbidden[plural+"/status"]
	current := s.store[fmt.Sprintf("%s/%s/%s", kind.kind, namespace, name)]
	s.mu.Unlock()
	if !ok || kind.prefix != prefix {
		return false
	}
	switch {
	case denied:
		send(w, 403, status(403, "Forbidden", fmt.Sprintf("%s.%s %q is forbidden: User \"tester\" cannot update resource \"%s/status\"", plural, kind.group, name, plural)))
		return true
	case current == nil:
		send(w, 404, status(404, "NotFound", fmt.Sprintf("%s.%s %q not found", plural, kind.group, name)))
		return true
	case r.Method == http.MethodGet:
		send(w, 200, current)
		return true
	case r.Method != http.MethodPut && r.Method != http.MethodPatch:
		send(w, 405, status(405, "MethodNotAllowed", r.Method+" is not supported on status"))
		return true
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
	written, err := decode(body)
	if err != nil {
		send(w, 400, status(400, "BadRequest", err.Error()))
		return true
	}
	meta, _ := written["metadata"].(Object)
	now, _ := current["metadata"].(Object)
	if version, _ := meta["resourceVersion"].(string); version != "" && version != now["resourceVersion"] {
		send(w, 409, status(409, "Conflict", fmt.Sprintf("Operation cannot be fulfilled on %s.%s %q: the object has been modified; please apply your changes to the latest version and try again", plural, kind.group, name)))
		return true
	}
	next := deepCopy(current)
	if r.Method == http.MethodPut {
		next["status"] = written["status"]
	} else {
		next["status"] = merge(next["status"], written["status"], strings.HasPrefix(r.Header.Get("Content-Type"), "application/strategic-merge-patch"))
	}
	if r.URL.Query().Get("dryRun") != "All" {
		next = s.Put("MODIFIED", next)
	}
	send(w, 200, next)
	return true
}
