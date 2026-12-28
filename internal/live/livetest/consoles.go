package livetest

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"sync"
	"time"
)

// ServePod makes h answer behind a port of a pod, in place of the line of text every other port
// answers. The handler belongs to the server and not to a connection, so what it remembers (a
// session, a counter) outlives a dropped port forward. Every request it gets is in the request log
// as /_fakeapi/pods/<namespace>/<pod>:<port>/<path>.
func (s *Server) ServePod(namespace, pod string, port int, h http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.podHTTP == nil {
		s.podHTTP = map[string]http.Handler{}
	}
	s.podHTTP[podAddress(namespace, pod, port)] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.record(r.Method, PodsPath+podAddress(namespace, pod, port)+r.URL.EscapedPath()+rawSuffix(r))
		h.ServeHTTP(w, r)
	})
}

// PodsPath is where the request log shows what reached the handlers of ServePod.
const PodsPath = "/_fakeapi/pods/"

func podAddress(namespace, pod string, port int) string {
	return fmt.Sprintf("%s/%s:%d", namespace, pod, port)
}

// podHandler is what ServePod put behind the pod's port, or nil.
func (s *Server) podHandler(namespace, pod string, port int) http.Handler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.podHTTP[podAddress(namespace, pod, port)]
}

// record adds a request to the log behind Requests and RecordedPath.
func (s *Server) record(method, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqSeq++
	s.requests = append(s.requests, path)
	s.reqLog = append(s.reqLog, Recorded{N: s.reqSeq, Method: method, Path: path})
	if len(s.requests) > maxRequests { // bounded, so a server that runs all night stays small
		s.requests = append([]string(nil), s.requests[len(s.requests)-maxRequests/2:]...)
		s.reqLog = append([]Recorded(nil), s.reqLog[len(s.reqLog)-maxRequests/2:]...)
	}
}

//go:embed consoles/queues.html
var queuesPage []byte

//go:embed consoles/queues.js
var queuesScript []byte

// QueueConsole stands in for the RabbitMQ management console: a page whose script signs in, keeps
// the login in the browser and asks a JSON API for its numbers (see consoles/queues.js). Its script
// takes the sign-in form over only after late; until then the browser itself would send the form.
func QueueConsole(user, password string, late time.Duration) http.Handler {
	var mu sync.Mutex
	asked, consumers := 0, 0
	messages := func() int {
		mu.Lock()
		defer mu.Unlock()
		asked++
		return 100 + asked
	}
	answer := func(v func(r *http.Request) any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if u, p, _ := r.BasicAuth(); u != user || p != password {
				send(w, 401, Object{"error": "not_authorized", "reason": "Not_Authorized"})
				return
			}
			send(w, 200, v(r))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "script-src 'self' 'unsafe-inline'; object-src 'self'; frame-ancestors 'self'")
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = w.Write(bytes.ReplaceAll(queuesPage, []byte("@LATE@"), strconv.AppendInt(nil, late.Milliseconds(), 10)))
	})
	mux.HandleFunc("GET /js/queues.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write(queuesScript)
	})
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) { send(w, 200, "4.1.0") })
	mux.HandleFunc("GET /api/whoami", answer(func(*http.Request) any { return Object{"name": user, "tags": []any{"administrator"}} }))
	mux.HandleFunc("GET /api/overview", answer(func(*http.Request) any { return Object{"messages": messages()} }))
	mux.HandleFunc("GET /api/queues", answer(func(*http.Request) any {
		return []any{Object{"name": "orders", "messages": messages()}, Object{"name": "payments.retry", "messages": 3}}
	}))
	// /api/queues/%2F/<name>: a wildcard of ServeMux does not match the encoded slash.
	mux.HandleFunc("GET /api/queues/", answer(func(r *http.Request) any {
		n := messages()
		mu.Lock()
		defer mu.Unlock()
		return Object{"name": path.Base(r.URL.Path), "messages": n, "consumers": consumers}
	}))
	// A queue with consumers has one more part on its page: tests change the shape of a page with it.
	mux.HandleFunc("POST /api/consumers", answer(func(r *http.Request) any {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 16))
		mu.Lock()
		defer mu.Unlock()
		consumers, _ = strconv.Atoi(string(body))
		return consumers
	}))
	mux.HandleFunc("GET /api/users", answer(func(*http.Request) any { return []any{Object{"name": user}} }))
	mux.HandleFunc("PUT /api/users", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	return mux
}

// FormConsole stands in for a console whose server signs in (the SeaweedFS admin does it this way):
// the form is posted with a hidden token that belongs to a cookie, a right login sets an HttpOnly
// session cookie and leads to /admin whatever page was asked for, a wrong one leads back to the form
// with a message, and every page is a document of its own.
func FormConsole(title, user, password string) http.Handler {
	var mu sync.Mutex
	tokens := map[string]string{} // the visit cookie -> its form's token
	sessions := map[string]bool{}
	fresh := func() string {
		raw := make([]byte, 16)
		_, _ = rand.Read(raw)
		return hex.EncodeToString(raw)
	}
	cookie := func(r *http.Request, name string) string {
		if c, err := r.Cookie(name); err == nil {
			return c.Value
		}
		return ""
	}
	page := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>%[1]s</title><script>document.cookie = "theme=auto; path=/"</script></head><body>%[2]s</body></html>`, html.EscapeString(title), body)
	}
	inside := func(body func(r *http.Request) string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			ok := sessions[cookie(r, "session")]
			mu.Unlock()
			if !ok {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			page(w, `<nav><a href="/admin">Dashboard</a> <a href="/files?path=/">Files</a> <a href="/logout">Logout</a></nav>`+body(r))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", inside(func(*http.Request) string { return "<h1>Dashboard</h1>" }))
	mux.HandleFunc("GET /admin", inside(func(*http.Request) string { return "<h1>Dashboard</h1>" }))
	mux.HandleFunc("GET /files", inside(func(r *http.Request) string {
		return "<h1>Files</h1><p id=\"path\">" + html.EscapeString(r.URL.Query().Get("path")) + `</p><input type="text" name="filter">`
	}))
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		visit, token := fresh(), fresh()
		mu.Lock()
		tokens[visit] = token
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "visit", Value: visit, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		message := ""
		if text := r.URL.Query().Get("error"); text != "" {
			message = `<div class="alert alert-danger">` + html.EscapeString(text) + `</div>`
		}
		page(w, message+`<form method="POST" action="/login"><input type="hidden" name="csrf_token" value="`+token+`"><input type="text" id="username" name="username" required><input type="password" id="password" name="password" required><button type="submit">Sign In</button></form>`)
	})
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refuse := func(why string) { http.Redirect(w, r, "/login?error="+url.QueryEscape(why), http.StatusSeeOther) }
		if token := tokens[cookie(r, "visit")]; token == "" || r.PostFormValue("csrf_token") != token {
			refuse("Invalid token")
			return
		}
		if r.PostFormValue("username") != user || r.PostFormValue("password") != password {
			refuse("Invalid username or password")
			return
		}
		session := fresh()
		sessions[session] = true
		http.SetCookie(w, &http.Cookie{Name: "session", Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400})
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /logout", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		delete(sessions, cookie(r, "session"))
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "session", Path: "/", MaxAge: -1})
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
	return mux
}

// RabbitMQ is one instance of SeedRabbitMQ. Operator says whether it has the shape the RabbitMQ
// Cluster Operator gives it (its labels, and the login in <name>-default-user) or that of a plain
// deployment, whose login comes from a Secret through its environment.
type RabbitMQ struct {
	Namespace, Name, User, Password string
	Operator                        bool
	Late                            time.Duration // see QueueConsole
}

// Pod is the instance's only pod, which serves its console on ConsolePort.
func (q RabbitMQ) Pod() string { return q.Name + "-server-0" }

// ConsolePort is the port of the management console.
const ConsolePort = 15672

// RabbitMQs are the instances SeedRabbitMQ adds.
var RabbitMQs = []RabbitMQ{
	{Namespace: "mq", Name: "orders-mq", User: "default_user_orders", Password: "orders-mq-pass", Operator: true},
	{Namespace: "billing", Name: "billing-mq", User: "billing", Password: "billing-mq-pass", Late: 400 * time.Millisecond},
}

// SeedRabbitMQ adds the namespaces, a StatefulSet, a pod, a Service and the login Secret of each
// instance of RabbitMQs, with a QueueConsole behind the management port. Call it after SeedCluster.
func SeedRabbitMQ(s *Server, now time.Time) {
	started := now.Add(-26 * time.Hour).UTC().Format(time.RFC3339)
	for _, q := range RabbitMQs {
		meta := func(kind, name string, labels Object) Object {
			m := Object{"name": name, "uid": fmt.Sprintf("uid-%s-%s-%s", kind, q.Namespace, name), "creationTimestamp": started}
			if kind != "ns" {
				m["namespace"] = q.Namespace
			}
			if labels != nil {
				m["labels"] = labels
			}
			return m
		}
		s.keepStill(q.Namespace)
		s.seed(Object{"kind": "Namespace", "apiVersion": "v1", "metadata": meta("ns", q.Namespace, nil), "status": Object{"phase": "Active"}})
		labels := Object{"app": q.Name}
		secret, userKey, passwordKey := q.Name+"-login", "user", "pass"
		env := []any{
			Object{"name": "RABBITMQ_DEFAULT_USER", "valueFrom": Object{"secretKeyRef": Object{"name": secret, "key": userKey}}},
			Object{"name": "RABBITMQ_DEFAULT_PASS", "valueFrom": Object{"secretKeyRef": Object{"name": secret, "key": passwordKey}}},
		}
		if q.Operator {
			labels = Object{"app.kubernetes.io/name": q.Name, "app.kubernetes.io/component": "rabbitmq", "app.kubernetes.io/part-of": "rabbitmq"}
			secret, userKey, passwordKey, env = q.Name+"-default-user", "username", "password", nil
		}
		container := Object{"name": "rabbitmq", "image": "rabbitmq:4.1.0-management",
			"ports":     []any{Object{"name": "amqp", "containerPort": 5672, "protocol": "TCP"}, Object{"name": "management", "containerPort": ConsolePort, "protocol": "TCP"}},
			"resources": Object{"requests": Object{"cpu": "500m", "memory": "1Gi"}, "limits": Object{"memory": "2Gi"}}}
		if env != nil {
			container["env"] = env
		}
		set := Object{"kind": "StatefulSet", "apiVersion": "apps/v1", "metadata": meta("sts", q.Name+"-server", labels),
			"spec":   Object{"replicas": 1, "serviceName": q.Name + "-nodes", "selector": Object{"matchLabels": labels}, "template": Object{"metadata": Object{"labels": labels}, "spec": Object{"containers": []any{container}}}},
			"status": Object{"replicas": 1, "readyReplicas": 1, "currentReplicas": 1, "updatedReplicas": 1, "availableReplicas": 1}}
		s.seed(set)
		pod := meta("pod", q.Pod(), labels)
		pod["ownerReferences"] = []any{Object{"apiVersion": "apps/v1", "kind": "StatefulSet", "name": q.Name + "-server", "uid": set["metadata"].(Object)["uid"], "controller": true}}
		s.seed(Object{"kind": "Pod", "apiVersion": "v1", "metadata": pod,
			"spec": Object{"nodeName": "node-00", "restartPolicy": "Always", "containers": []any{container}},
			"status": Object{"phase": "Running", "podIP": "172.16.0.250", "hostIP": "10.0.0.10", "startTime": started,
				"conditions": []any{Object{"type": "PodScheduled", "status": "True"}, Object{"type": "Initialized", "status": "True"}, Object{"type": "ContainersReady", "status": "True"}, Object{"type": "Ready", "status": "True"}},
				"containerStatuses": []any{Object{"name": "rabbitmq", "ready": true, "started": true, "restartCount": 0, "image": "rabbitmq:4.1.0-management",
					"state": Object{"running": Object{"startedAt": started}}, "lastState": Object{}}}}})
		s.seed(Object{"kind": "Service", "apiVersion": "v1", "metadata": meta("svc", q.Name, labels),
			"spec": Object{"type": "ClusterIP", "clusterIP": "10.96.250.10", "selector": labels, "ports": []any{
				Object{"name": "amqp", "port": 5672, "targetPort": "amqp", "protocol": "TCP"}, Object{"name": "management", "port": ConsolePort, "targetPort": "management", "protocol": "TCP"}}}})
		encoded := func(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }
		s.seed(Object{"kind": "Secret", "apiVersion": "v1", "type": "Opaque", "metadata": meta("secret", secret, nil),
			"data": Object{userKey: encoded(q.User), passwordKey: encoded(q.Password)}})
		s.ServePod(q.Namespace, q.Pod(), ConsolePort, QueueConsole(q.User, q.Password, q.Late))
	}
}
