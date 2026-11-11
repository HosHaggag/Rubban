// Package servertest starts a real Backend with a fake command runner, so a feature package can
// drive its routes exactly as the browser does and check which commands they ran. It is the
// exported form of the fixture internal/server's own tests use.
package servertest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/HosHaggag/rubban/internal/server"
)

// Call is one command the Backend asked the runner for.
type Call struct {
	Command string
	Args    []string
	Opts    server.RunOptions
}

// Handler answers one command. Args are the command's arguments; the command itself is in Call.
type Handler func(c Call) server.Result

// Fixture is a started Backend. Every command it runs is answered by the handler and logged.
type Fixture struct {
	T    *testing.T
	B    *server.Backend
	Conn server.Connection

	mu  sync.Mutex
	log []Call
}

// Response is what a route answered: the status, the decoded JSON object when the body was one,
// the headers and the raw body.
type Response struct {
	Status int
	Value  map[string]any
	Header http.Header
	Raw    []byte
}

// New starts a Backend whose kubectl and helm are "test-kubectl" and "test-helm", answered by
// handler. A nil handler answers every command with an empty list. The Backend is closed when
// the test ends.
func New(t *testing.T, handler Handler) *Fixture {
	t.Helper()
	f := &Fixture{T: t}
	if handler == nil {
		handler = func(Call) server.Result { return Out(map[string]any{"items": []any{}}, 0) }
	}
	runner := func(ctx context.Context, command string, args []string, opts server.RunOptions) (server.Result, error) {
		c := Call{command, args, opts}
		f.mu.Lock()
		f.log = append(f.log, c)
		f.mu.Unlock()
		return handler(c), nil
	}
	ui := fstest.MapFS{
		"index.html": {Data: []byte(`<meta name="rubban-token" content="__RUBBAN_TOKEN__">`)},
		"app.js":     {Data: []byte("console.log(1)")},
		"xterm.css":  {Data: []byte(".xterm{}")},
		"secret.txt": {Data: []byte("nope")},
	}
	f.B = server.New(server.Options{DataDir: filepath.Join(t.TempDir(), "data"), KubectlPath: "test-kubectl", HelmPath: "test-helm", Runner: runner, UI: ui})
	conn, err := f.B.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	f.Conn = conn
	t.Cleanup(func() { f.B.Close() })
	return f
}

// NewArgs is New for handlers that only look at the arguments and options.
func NewArgs(t *testing.T, handler func(args []string, opts server.RunOptions) server.Result) *Fixture {
	t.Helper()
	if handler == nil {
		return New(t, nil)
	}
	return New(t, func(c Call) server.Result { return handler(c.Args, c.Opts) })
}

// Do sends one authenticated request. A nil body sends no body; any other body is sent as JSON.
// A header with an empty value is removed from the request.
func (f *Fixture) Do(method, route string, body any, headers map[string]string) Response {
	f.T.Helper()
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, f.Conn.URL+route, rd)
	req.Header.Set("X-Rubban-Token", f.Conn.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.T.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	return Response{res.StatusCode, value, res.Header, raw}
}

// Get sends a GET.
func (f *Fixture) Get(route string) Response { return f.Do("GET", route, nil, nil) }

// Post sends a JSON POST.
func (f *Fixture) Post(route string, body any) Response { return f.Do("POST", route, body, nil) }

// Commands returns every command run so far, in order.
func (f *Fixture) Commands() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.log...)
}

// Last is the most recent command. It fails the test when nothing ran.
func (f *Fixture) Last() Call {
	cmds := f.Commands()
	if len(cmds) == 0 {
		f.T.Fatal("no command was run")
	}
	return cmds[len(cmds)-1]
}

// Find returns the commands whose arguments satisfy the predicate.
func (f *Fixture) Find(match func(args []string) bool) []Call {
	var out []Call
	for _, c := range f.Commands() {
		if match(c.Args) {
			out = append(out, c)
		}
	}
	return out
}

// Out is a successful command whose stdout is v: a string as is, anything else as JSON.
func Out(v any, code int) server.Result {
	if s, ok := v.(string); ok {
		return server.Result{Stdout: s, Code: code}
	}
	data, _ := json.Marshal(v)
	return server.Result{Stdout: string(data), Code: code}
}

// Fail is a command that exited 1 with stderr.
func Fail(stderr string) server.Result { return server.Result{Stderr: stderr, Code: 1} }

// HasArg reports whether args contains want.
func HasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// RawPath is the value of a kubectl --raw= argument, or "".
func RawPath(args []string) string {
	for _, a := range args {
		if len(a) > 6 && a[:6] == "--raw=" {
			return a[6:]
		}
	}
	return ""
}
