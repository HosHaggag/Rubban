// Package logs serves /api/logs: one container's log stream, or, for a label selector, every
// container of every matching pod at once. It also builds the kubectl logs arguments the incident
// snapshot reuses (Args).
package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
	"github.com/coder/websocket"
)

// Backend is what this package needs from the server.
type Backend interface {
	server.WebSockets
	server.Cluster
	server.Tools
	server.Credentials
	server.Processes
	server.Children
	server.Identities
	RunnerInjected() bool
}

// maxPodStreams is how many containers of one pod kubectl may follow at once. It refuses more than five
// unless told so, init containers included; all of them are streams of the one kubectl, so this is only
// a number no pod reaches.
const maxPodStreams = 100

// Args builds the kubectl logs command for a /api/logs request.
func Args(query map[string]string) ([]string, error) {
	get := func(k string) any {
		if v, ok := query[k]; ok {
			return v
		}
		return nil
	}
	ctxArgs, err := validate.ContextArgs(get("context"))
	if err != nil {
		return nil, err
	}
	nsArgs, err := validate.NamespaceArgs(get("namespace"), false)
	if err != nil {
		return nil, err
	}
	args := append(append(ctxArgs, nsArgs...), "logs")
	if query["selector"] != "" {
		sel, err := validate.TextOpt(query["selector"], "selector", true, 2000)
		if err != nil {
			return nil, err
		}
		if !validate.SelectorRE.MatchString(sel) || strings.Contains(sel, "--") {
			return nil, apierr.Bad("Invalid label selector")
		}
		max, err := validate.Integer(get("maxRequests"), "max log requests", 1, 50, validate.Fallback(20))
		if err != nil {
			return nil, err
		}
		args = append(args, "--selector="+sel, "--prefix=true", fmt.Sprintf("--max-log-requests=%d", max))
		if query["container"] == "" {
			args = append(args, "--all-containers=true")
		}
	} else {
		pod, err := validate.Name(get("pod"), "pod")
		if err != nil {
			return nil, err
		}
		args = append(args, pod)
	}
	follow := "true"
	if query["follow"] == "false" {
		follow = "false"
	}
	tail, err := validate.Integer(get("tail"), "tail lines", -1, 100000, validate.Fallback(100))
	if err != nil {
		return nil, err
	}
	args = append(args, "--follow="+follow, fmt.Sprintf("--tail=%d", tail))
	switch c := query["container"]; {
	case c == "*":
		args = append(args, "--all-containers=true")
		if query["selector"] == "" {
			args = append(args, "--prefix=true", fmt.Sprintf("--max-log-requests=%d", maxPodStreams))
		}
	case c != "":
		name, err := validate.Name(c, "container")
		if err != nil {
			return nil, err
		}
		args = append(args, "--container="+name)
	}
	if query["timestamps"] == "true" {
		args = append(args, "--timestamps=true")
	}
	if query["since"] != "" {
		n, err := validate.Integer(get("since"), "since seconds", 1, 30*86400, nil)
		if err != nil {
			return nil, err
		}
		args = append(args, fmt.Sprintf("--since=%ds", n))
	}
	if query["sinceTime"] != "" {
		at, err := sinceTime(query)
		if err != nil {
			return nil, err
		}
		args = append(args, "--since-time="+at)
	}
	if p := query["previous"]; p == "true" {
		args = append(args, "--previous=true")
	} else if p != "" && p != "false" {
		return nil, apierr.Bad("Invalid previous-log flag")
	}
	return args, nil
}

// sinceTime is the sinceTime argument (an RFC 3339 instant) as kubectl's --since-time value, in UTC.
// It cannot be combined with since, and a time in the future (more than a minute of clock skew) is
// refused rather than answered with no lines.
func sinceTime(query map[string]string) (string, error) {
	if query["since"] != "" {
		return "", apierr.Bad("Give since or sinceTime, not both")
	}
	at, err := time.Parse(time.RFC3339Nano, query["sinceTime"])
	if err != nil {
		return "", apierr.Bad("Since time must be an RFC 3339 instant such as 2026-12-15T03:12:00Z")
	}
	if at.After(time.Now().Add(time.Minute)) {
		return "", apierr.Bad("Since time is in the future")
	}
	return at.UTC().Format(time.RFC3339), nil
}

func init() {
	server.RegisterStream("/api/logs", func(b *server.Backend, w http.ResponseWriter, r *http.Request) { serveLogs(b, w, r) })
}

// noteServerMoved sends a control frame when the stream's context name comes to mean another server
// (the kubectl following the logs stays connected to the cluster it was started against), and one
// when it means that cluster again.
func noteServerMoved(b Backend, conn *websocket.Conn, ctx context.Context, kubeContext string) {
	b.FollowServer(ctx, kubeContext, func(moved bool) {
		data, _ := json.Marshal(map[string]any{"type": "moved", "moved": moved, "context": kubeContext})
		_ = conn.Write(ctx, websocket.MessageBinary, data)
	})
}

func serveLogs(b Backend, w http.ResponseWriter, r *http.Request) {
	conn, err := b.AcceptWS(w, r)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	fail := func(code websocket.StatusCode, reason string, err error) {
		_ = conn.Write(ctx, websocket.MessageText, []byte("[error] "+apierr.ShortError(err)+"\n"))
		_ = conn.Close(code, reason)
	}
	query := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			query[k] = v[len(v)-1]
		}
	}
	if kubeContext := query["context"]; kubeContext != "" && query["follow"] == "true" {
		go noteServerMoved(b, conn, ctx, kubeContext)
	}
	// A selector follows every pod of the workload, new ones included.
	if query["selector"] != "" {
		serveMultiLogs(b, conn, ctx, cancel, query)
		return
	}
	args, err := Args(query)
	if err != nil {
		fail(websocket.StatusPolicyViolation, "Invalid log request", err)
		return
	}
	tool, err := b.RequireTool("kubectl")
	if err != nil {
		fail(websocket.StatusPolicyViolation, "Invalid log request", err)
		return
	}
	if b.RunnerInjected() {
		fail(websocket.StatusInternalError, "Log command failed", apierr.New("The injected runner does not support streaming commands", 503))
		return
	}
	cmd := exec.Command(tool, args...)
	procutil.Configure(cmd)
	cmd.Env = b.KubeEnv()
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		fail(websocket.StatusInternalError, "Log command failed", err)
		return
	}
	untrack := b.TrackProcess(cmd.Process)
	// Reading drives close detection; closing the socket kills kubectl.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()
	// A stream that ended by itself cancels too: by then the process number can belong to another program.
	var exited atomic.Bool
	go func() {
		<-ctx.Done()
		if !exited.Load() {
			procutil.Kill(cmd.Process)
		}
	}()
	var wmu sync.Mutex
	var wg sync.WaitGroup
	pipe := func(rd io.Reader) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		var carry textCarry
		send := func(text string) bool {
			if text == "" {
				return true
			}
			wmu.Lock()
			werr := conn.Write(ctx, websocket.MessageText, []byte(text))
			wmu.Unlock()
			if werr != nil {
				cancel()
				return false
			}
			return true
		}
		for {
			n, err := rd.Read(buf)
			if n > 0 && !send(carry.next(buf[:n])) {
				return
			}
			if err != nil {
				send(carry.flush())
				return
			}
		}
	}
	wg.Add(2)
	go pipe(stdout)
	go pipe(stderr)
	wg.Wait()
	waitErr := cmd.Wait()
	exited.Store(true)
	untrack()
	if ctx.Err() != nil {
		_ = conn.CloseNow()
		return
	}
	if waitErr != nil {
		code := -1
		if ee, ok := waitErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf("\n[process exited with code %d]\n", code)))
	}
	_ = conn.Close(websocket.StatusNormalClosure, "Log stream ended")
}
