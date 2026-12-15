package livetest

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var logRE = regexp.MustCompile(`^/api/v1/namespaces/([^/]+)/pods/([^/]+)/log$`)

// podLog is the fake output of one container: a start-up banner, request lines, a few warnings,
// one Arabic line, and for a crash-looping pod an error before each exit. One pod in fifty is
// chatty: two thousand long lines with Arabic text, so a log is far bigger than one pipe read.
// Pods whose number ends in 9, 11 or 13 (mod 50) write JSON lines, ANSI colour codes, or one line
// of about 200 KB.
func podLog(pod Object, container string, previous bool) []string {
	if isSecretsPod(pod) {
		return secretsLog()
	}
	meta, _ := pod["metadata"].(Object)
	name, _ := meta["name"].(string)
	n, _ := strconv.Atoi(name[strings.LastIndex(name, "-")+1:])
	crashing := waitingReason(pod) == "CrashLoopBackOff"
	var lines []string
	add := func(level, text string) { lines = append(lines, level+" "+text) }
	add("INFO", fmt.Sprintf("starting %s (container %s) version 1.4.%d", name, container, n%9))
	add("INFO", "listening on :8080")
	add("INFO", "تم تشغيل الخدمة بنجاح: رُبّان")
	count := 40
	if n%50 == 5 {
		count = 2000
	}
	switch n % 50 {
	case 9: // JSON lines, as structured loggers write them
		for i := 0; i < count; i++ {
			lines = append(lines, fmt.Sprintf(`{"ts":"2026-12-14T10:%02d:%02d.%03dZ","level":"%s","msg":"request served","path":"/api/orders/%d","status":%d,"duration_ms":%d,"user":"ضيف"}`,
				i/60%60, i%60, i*7%1000, []string{"info", "info", "warn", "error"}[i%4], i, []int{200, 200, 404, 500}[i%4], 3+i%40))
		}
		return lines
	case 11: // ANSI colour codes, as many CLIs and dev servers print
		for i := 0; i < count; i++ {
			colour, level := "\x1b[32m", "INFO"
			if i%7 == 3 {
				colour, level = "\x1b[33m", "WARN"
			} else if i%11 == 5 {
				colour, level = "\x1b[31;1m", "ERROR"
			}
			lines = append(lines, fmt.Sprintf("%s%s\x1b[0m \x1b[2m%02d:%02d\x1b[0m worker %d processed batch %d", colour, level, i/60%60, i%60, i%4, i))
		}
		return lines
	case 13: // one enormous line (a dumped payload) between ordinary ones
		lines = append(lines, "INFO dumping payload: "+strings.Repeat(`{"k":"v","n":12345,"s":"رُبّان"},`, 6000)+"END")
	}
	for i := 0; i < count; i++ {
		switch {
		case n%50 == 5:
			add("INFO", fmt.Sprintf("GET /api/orders/%d 200 %dms user=ضيف trace=%08x payload=%s", i, 3+i%40, i*7919, strings.Repeat("بيانات", 10)))
		case i%13 == 7:
			add("WARN", fmt.Sprintf("slow query: SELECT * FROM orders WHERE id=%d took %dms", i, 200+i))
		default:
			add("INFO", fmt.Sprintf("GET /healthz 200 %dms trace=%08x", 1+i%5, i*104729))
		}
	}
	if crashing || previous {
		add("ERROR", "panic: runtime error: invalid memory address or nil pointer dereference")
		add("ERROR", "goroutine 1 [running]: main.loadConfig() /app/main.go:42 +0x1d")
	}
	return lines
}

// serveLog answers GET …/pods/<name>/log like the API server: container, tailLines, limitBytes,
// timestamps, previous and follow (one new line a second until the client leaves).
func (s *Server) serveLog(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.Lock()
	pod := s.store["Pod/"+namespace+"/"+name]
	s.mu.Unlock()
	if pod == nil {
		send(w, 404, status(404, "NotFound", fmt.Sprintf("pods %q not found", name)))
		return
	}
	q := r.URL.Query()
	container := q.Get("container")
	var names []string
	for _, c := range pod["spec"].(Object)["containers"].([]any) {
		names = append(names, c.(Object)["name"].(string))
	}
	if container == "" {
		if len(names) > 1 {
			send(w, 400, status(400, "BadRequest", fmt.Sprintf("a container name must be specified for pod %s, choose one of: %v", name, names)))
			return
		}
		container = names[0]
	}
	known := false
	for _, n := range names {
		known = known || n == container
	}
	if !known {
		send(w, 400, status(400, "BadRequest", fmt.Sprintf("container %s is not valid for pod %s", container, name)))
		return
	}
	previous := q.Get("previous") == "true"
	if previous && waitingReason(pod) != "CrashLoopBackOff" {
		send(w, 400, status(400, "BadRequest", fmt.Sprintf("previous terminated container %q in pod %q not found", container, name)))
		return
	}
	lines := podLog(pod, container, previous)
	if tail, err := strconv.Atoi(q.Get("tailLines")); err == nil && tail >= 0 && tail < len(lines) {
		lines = lines[len(lines)-tail:]
	}
	start := time.Now().Add(-time.Duration(len(lines)) * time.Second)
	stamp := func(i int, line string) string {
		if q.Get("timestamps") == "true" {
			return start.Add(time.Duration(i)*time.Second).UTC().Format(time.RFC3339Nano) + " " + line
		}
		return line
	}
	var body strings.Builder
	for i, line := range lines {
		body.WriteString(stamp(i, line) + "\n")
	}
	out := body.String()
	if limit, err := strconv.Atoi(q.Get("limitBytes")); err == nil && limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(out))
	if q.Get("follow") != "true" || previous {
		return
	}
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for i := 0; ; i++ {
		select {
		case <-r.Context().Done():
			return
		case now := <-ticker.C:
			line := fmt.Sprintf("INFO GET /healthz 200 1ms tick=%d", i)
			if q.Get("timestamps") == "true" {
				line = now.UTC().Format(time.RFC3339Nano) + " " + line
			}
			if _, err := w.Write([]byte(line + "\n")); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}
