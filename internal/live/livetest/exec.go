package livetest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

// Pod terminals the way kubectl 1.30 and later open them: exec and attach are a WebSocket upgrade of
// GET …/pods/<name>/exec (or /attach) with the subprotocol v5.channel.k8s.io (v4.channel.k8s.io
// accepted too). Every binary message starts with its channel: 0 stdin, 1 stdout, 2 stderr, 3 the
// final status, 4 a terminal resize ({"Width":…,"Height":…}); in v5, [255, n] closes channel n.
// kubectl falls back to SPDY only when the WebSocket upgrade fails, which it does not here.
//
// Behind it runs a tiny shell: echo, hostname, pwd, stty size, true, false,
// exit N and $VAR / $? expansion, with a prompt and line editing when a TTY is asked for.
var execRE = regexp.MustCompile(`^/api/v1/namespaces/([^/]+)/pods/([^/]+)/(exec|attach)$`)

const (
	chanStdin  = 0
	chanStdout = 1
	chanStderr = 2
	chanStatus = 3
	chanResize = 4
	chanClose  = 255
)

// Subprotocols the fake offers for exec and attach, newest first.
var execProtocols = []string{"v5.channel.k8s.io", "v4.channel.k8s.io"}

// podContainers returns a pod and its container names, or writes the API server's answer and nil.
func (s *Server) podContainers(w http.ResponseWriter, namespace, name string) (Object, []string) {
	s.mu.Lock()
	pod := s.store["Pod/"+namespace+"/"+name]
	s.mu.Unlock()
	if pod == nil {
		send(w, 404, status(404, "NotFound", fmt.Sprintf("pods %q not found", name)))
		return nil, nil
	}
	var names []string
	spec, _ := pod["spec"].(Object)
	containers, _ := spec["containers"].([]any)
	for _, c := range containers {
		if m, ok := c.(Object); ok {
			n, _ := m["name"].(string)
			names = append(names, n)
		}
	}
	return pod, names
}

func (s *Server) serveExec(w http.ResponseWriter, r *http.Request, namespace, name, verb string) {
	if r.Method == http.MethodPost {
		// What kubectl sends only after a failed WebSocket upgrade (an SPDY upgrade).
		send(w, 400, status(400, "BadRequest", "this fake API server serves "+verb+" over WebSocket ("+execProtocols[0]+") only, not SPDY"))
		return
	}
	pod, names := s.podContainers(w, namespace, name)
	if pod == nil {
		return
	}
	q := r.URL.Query()
	container := q.Get("container")
	if container == "" {
		if len(names) != 1 {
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
	if phase := podPhase(pod); phase != "Running" {
		send(w, 400, status(400, "BadRequest", fmt.Sprintf("unable to upgrade connection: pod %s is not running (phase %s)", name, phase)))
		return
	}
	command := q["command"]
	if verb == "exec" && len(command) == 0 {
		send(w, 400, status(400, "BadRequest", "you must specify at least 1 command"))
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: execProtocols, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	if conn.Subprotocol() == "" {
		_ = conn.Close(websocket.StatusProtocolError, "no supported subprotocol (want "+strings.Join(execProtocols, " or ")+")")
		return
	}
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.untrackSession(s.trackSession(cancel))
	sh := &miniShell{conn: conn, ctx: ctx, tty: q.Get("tty") == "true", stdin: q.Get("stdin") == "true", v5: conn.Subprotocol() == "v5.channel.k8s.io",
		vars: map[string]string{"HOSTNAME": name, "HOME": "/root", "PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
			"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443", "POD_NAMESPACE": namespace, "CONTAINER": container},
		rows: 24, cols: 80}
	if sh.tty {
		sh.vars["TERM"] = "xterm"
	}
	code := sh.run(verb, command)
	sh.finish(code)
}

// trackSession and untrackSession keep the cancel functions of open exec, attach and port-forward
// connections, so CutSessions can end them all at once.
func (s *Server) trackSession(cancel context.CancelFunc) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[int]context.CancelFunc{}
	}
	s.sessionSeq++
	s.sessions[s.sessionSeq] = cancel
	return s.sessionSeq
}

func (s *Server) untrackSession(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
}

// CutSessions ends every open exec, attach and port-forward connection, as a node or network
// failure would. It returns how many it ended.
func (s *Server) CutSessions() int {
	s.mu.Lock()
	fns := make([]context.CancelFunc, 0, len(s.sessions))
	for _, fn := range s.sessions {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return len(fns)
}

type miniShell struct {
	conn       *websocket.Conn
	ctx        context.Context
	tty, stdin bool
	v5         bool
	vars       map[string]string
	last       int // $?
	mu         sync.Mutex
	rows, cols int
}

func (sh *miniShell) write(channel byte, text string) {
	if text == "" {
		return
	}
	if sh.tty {
		channel = chanStdout // a TTY merges stderr into stdout
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	_ = sh.conn.Write(sh.ctx, websocket.MessageBinary, append([]byte{channel}, text...))
}

// finish sends the status the API server sends when the process ends, then closes.
func (sh *miniShell) finish(code int) {
	st := map[string]any{"metadata": map[string]any{}, "status": "Success"}
	if code != 0 {
		st = map[string]any{"metadata": map[string]any{}, "status": "Failure", "reason": "NonZeroExitCode",
			"message": fmt.Sprintf("command terminated with non-zero exit code: error executing command, exit code %d", code),
			"details": map[string]any{"causes": []any{map[string]any{"reason": "ExitCode", "message": strconv.Itoa(code)}}}}
	}
	raw, _ := json.Marshal(st)
	sh.mu.Lock()
	_ = sh.conn.Write(sh.ctx, websocket.MessageBinary, append([]byte{chanStatus}, raw...))
	sh.mu.Unlock()
	_ = sh.conn.Close(websocket.StatusNormalClosure, "")
}

// run decides between a one-off command and an interactive shell and returns the exit code.
func (sh *miniShell) run(verb string, command []string) int {
	interactive := verb == "attach"
	script := ""
	if verb == "exec" {
		base := command[0][strings.LastIndex(command[0], "/")+1:]
		isShell := base == "sh" || base == "bash" || base == "ash"
		switch {
		case isShell && len(command) >= 3 && command[1] == "-c":
			script = command[2]
			// Rubban's "prefer bash, else sh" line, or any script that ends in an exec of a shell.
			interactive = strings.Contains(script, "exec /bin/bash") || strings.Contains(script, "exec /bin/sh")
		case isShell:
			interactive = true
		default:
			script = strings.Join(command, " ")
		}
	}
	if !interactive {
		code := 0
		for _, line := range strings.FieldsFunc(script, func(r rune) bool { return r == ';' || r == '\n' }) {
			var exited bool
			if code, exited = sh.exec(line); exited {
				break
			}
		}
		return code
	}
	return sh.interact()
}

func (sh *miniShell) prompt() {
	if sh.tty {
		sh.write(chanStdout, "/ # ")
	}
}

// interact reads stdin until exit, end of input or the connection closing.
func (sh *miniShell) interact() int {
	if !sh.stdin {
		<-sh.ctx.Done()
		return 0
	}
	sh.prompt()
	var line []byte
	for {
		_, data, err := sh.conn.Read(sh.ctx)
		if err != nil || len(data) == 0 {
			return sh.last
		}
		switch data[0] {
		case chanResize:
			var size struct{ Width, Height int }
			if json.Unmarshal(data[1:], &size) == nil && size.Width > 0 && size.Height > 0 {
				sh.rows, sh.cols = size.Height, size.Width
			}
			continue
		case chanClose:
			if len(data) > 1 && data[1] == chanStdin {
				return sh.last // stdin closed: the shell sees end of input
			}
			continue
		case chanStdin:
		default:
			continue
		}
		for _, b := range data[1:] {
			switch {
			case b == 0x04 && len(line) == 0: // Ctrl+D on an empty line
				if sh.tty {
					sh.write(chanStdout, "exit\n")
				}
				return sh.last
			case b == 0x03: // Ctrl+C
				line = line[:0]
				if sh.tty {
					sh.write(chanStdout, "^C\n")
				}
				sh.last = 130
				sh.prompt()
			case b == 0x7f || b == 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					if sh.tty {
						sh.write(chanStdout, "\b \b")
					}
				}
			case b == '\r' || b == '\n':
				if b == '\n' && sh.tty {
					continue // a TTY sends \r; a lone \n after it is not a second line
				}
				if sh.tty {
					sh.write(chanStdout, "\n")
				}
				code, exited := sh.exec(string(line))
				line = line[:0]
				if exited {
					return code
				}
				sh.prompt()
			default:
				line = append(line, b)
				if sh.tty {
					sh.write(chanStdout, string([]byte{b}))
				}
			}
		}
	}
}

var varRE = regexp.MustCompile(`\$(\?|[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})`)

func (sh *miniShell) expand(word string) string {
	return varRE.ReplaceAllStringFunc(word, func(m string) string {
		key := strings.Trim(m[1:], "{}")
		if key == "?" {
			return strconv.Itoa(sh.last)
		}
		return sh.vars[key]
	})
}

// exec runs one command line and reports its exit code and whether the shell exits.
func (sh *miniShell) exec(line string) (int, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return sh.last, false
	}
	toStderr := false
	if n := len(fields); n > 1 && (fields[n-1] == ">&2" || fields[n-1] == "1>&2") {
		toStderr, fields = true, fields[:n-1]
	}
	out := func(text string) {
		if toStderr {
			sh.write(chanStderr, text)
		} else {
			sh.write(chanStdout, text)
		}
	}
	args := make([]string, len(fields))
	for i, f := range fields {
		args[i] = sh.expand(strings.Trim(f, `"'`))
	}
	code := 0
	switch args[0] {
	case "exit":
		if len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil {
				sh.write(chanStderr, "sh: exit: Illegal number: "+args[1]+"\n")
				n = 2
			}
			code = n & 0xff
		} else {
			code = sh.last
		}
		return code, true
	case "echo":
		out(strings.Join(args[1:], " ") + "\n")
	case "env":
		keys := make([]string, 0, len(sh.vars))
		for k := range sh.vars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out(k + "=" + sh.vars[k] + "\n")
		}
	case "hostname":
		out(sh.vars["HOSTNAME"] + "\n")
	case "pwd":
		out("/\n")
	case "true", ":":
	case "false":
		code = 1
	case "stty":
		if len(args) > 1 && args[1] == "size" && sh.tty {
			out(fmt.Sprintf("%d %d\n", sh.rows, sh.cols))
		} else if len(args) > 1 && args[1] == "size" {
			sh.write(chanStderr, "stty: standard input: Not a tty\n")
			code = 1
		}
	default:
		if i := strings.IndexByte(args[0], '='); i > 0 && len(args) == 1 {
			sh.vars[args[0][:i]] = args[0][i+1:]
			break
		}
		sh.write(chanStderr, "sh: "+args[0]+": not found\n")
		code = 127
	}
	sh.last = code
	return code, false
}
