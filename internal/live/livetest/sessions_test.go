package livetest

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const sessionPod = "/api/v1/namespaces/ns-00/pods/app-1-7c66c444db-00001"

func dialSession(t *testing.T, s *Server, path, protocol string) (*websocket.Conn, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+path, &websocket.DialOptions{Subprotocols: []string{protocol}})
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn, ctx
}

// readUntilStatus collects stdout and stderr until the status frame and returns all three.
func readUntilStatus(t *testing.T, ctx context.Context, conn *websocket.Conn) (stdout, stderr string, st map[string]any) {
	t.Helper()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read before the status frame: %v (stdout %q)", err, stdout)
		}
		switch data[0] {
		case chanStdout:
			stdout += string(data[1:])
		case chanStderr:
			stderr += string(data[1:])
		case chanStatus:
			if err := json.Unmarshal(data[1:], &st); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

func TestExecOneCommandAndExitCode(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 20, 1)
	SeedCluster(s, time.Now())
	q := url.Values{"command": {"sh", "-c", "echo hi $HOSTNAME; echo oops >&2; exit 3"}, "container": {"app-1"}, "stdout": {"true"}, "stderr": {"true"}}
	conn, ctx := dialSession(t, s, sessionPod+"/exec?"+q.Encode(), "v5.channel.k8s.io")
	if conn.Subprotocol() != "v5.channel.k8s.io" {
		t.Fatalf("subprotocol %q", conn.Subprotocol())
	}
	stdout, stderr, st := readUntilStatus(t, ctx, conn)
	if stdout != "hi app-1-7c66c444db-00001\n" || stderr != "oops\n" {
		t.Fatalf("stdout %q stderr %q", stdout, stderr)
	}
	causes := st["details"].(map[string]any)["causes"].([]any)
	if st["status"] != "Failure" || st["reason"] != "NonZeroExitCode" || causes[0].(map[string]any)["message"] != "3" {
		t.Fatalf("status %v", st)
	}
}

func TestExecInteractiveTTY(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 20, 1)
	SeedCluster(s, time.Now())
	script := "if [ -x /bin/bash ]; then exec /bin/bash; else exec /bin/sh; fi"
	q := url.Values{"command": {"/bin/sh", "-c", script}, "container": {"app-1"}, "stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}}
	conn, ctx := dialSession(t, s, sessionPod+"/exec?"+q.Encode(), "v4.channel.k8s.io")
	send := func(channel byte, text string) {
		if err := conn.Write(ctx, websocket.MessageBinary, append([]byte{channel}, text...)); err != nil {
			t.Fatal(err)
		}
	}
	send(chanResize, `{"Width":120,"Height":40}`)
	send(chanStdin, "echo ok$?\r")
	send(chanStdin, "stty size\r")
	send(chanStdin, "nope\r")
	send(chanStdin, "exit 0\r")
	stdout, stderr, st := readUntilStatus(t, ctx, conn)
	for _, want := range []string{"/ # ", "echo ok$?\r\nok0\r\n", "40 120\r\n", "sh: nope: not found\r\n"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout %q has no %q", stdout, want)
		}
	}
	if stderr != "" || st["status"] != "Success" {
		t.Fatalf("stderr %q status %v", stderr, st)
	}
}

func TestExecRefusals(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 20, 1)
	SeedCluster(s, time.Now())
	get := func(path string) (int, string) {
		res, err := http.Get(s.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	if code, body := get(sessionPod + "/exec?command=sh&container=nope"); code != 400 || !strings.Contains(body, "container nope is not valid") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := get("/api/v1/namespaces/ns-00/pods/missing/exec?command=sh"); code != 404 {
		t.Fatalf("missing pod: %d", code)
	}
	res, err := http.Post(s.URL+sessionPod+"/exec?command=sh", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("SPDY upgrade answered %d", res.StatusCode)
	}
}

// A minimal SPDY/3.1 client: enough to open kubectl's two streams and move bytes.
type spdyTestClient struct {
	t    *testing.T
	nc   io.ReadWriter
	r    *bufio.Reader
	zw   *zlib.Writer
	zbuf bytes.Buffer
}

func (c *spdyTestClient) synStream(id uint32, headers map[string]string, fin bool) {
	var raw bytes.Buffer
	_ = binary.Write(&raw, binary.BigEndian, uint32(len(headers)))
	for k, v := range headers {
		_ = binary.Write(&raw, binary.BigEndian, uint32(len(k)))
		raw.WriteString(k)
		_ = binary.Write(&raw, binary.BigEndian, uint32(len(v)))
		raw.WriteString(v)
	}
	if c.zw == nil {
		c.zw, _ = zlib.NewWriterLevelDict(&c.zbuf, zlib.DefaultCompression, spdyHeaderDictionary)
	}
	c.zbuf.Reset()
	_, _ = c.zw.Write(raw.Bytes())
	_ = c.zw.Flush()
	payload := binary.BigEndian.AppendUint32(nil, id)
	payload = append(payload, 0, 0, 0, 0, 0, 0)
	payload = append(payload, c.zbuf.Bytes()...)
	flags := byte(0)
	if fin {
		flags = spdyFlagFin
	}
	c.frame(append([]byte{0x80, spdyVersion, 0, spdySynStream, flags}, byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload))), payload)
}

func (c *spdyTestClient) data(id uint32, text string, fin bool) {
	flags := byte(0)
	if fin {
		flags = spdyFlagFin
	}
	head := binary.BigEndian.AppendUint32(nil, id)
	c.frame(append(head, flags, byte(len(text)>>16), byte(len(text)>>8), byte(len(text))), []byte(text))
}

func (c *spdyTestClient) frame(head, payload []byte) {
	if _, err := c.nc.Write(append(head, payload...)); err != nil {
		c.t.Fatal(err)
	}
}

// next returns the next frame: control type (0 for data), stream id, flags, payload.
func (c *spdyTestClient) next() (typ uint16, id uint32, flags byte, payload []byte) {
	var head [8]byte
	if _, err := io.ReadFull(c.r, head[:]); err != nil {
		c.t.Fatalf("read frame: %v", err)
	}
	payload = make([]byte, int(head[5])<<16|int(head[6])<<8|int(head[7]))
	if _, err := io.ReadFull(c.r, payload); err != nil {
		c.t.Fatal(err)
	}
	if head[0]&0x80 == 0 {
		return 0, binary.BigEndian.Uint32(head[0:4]) & 0x7fffffff, head[4], payload
	}
	typ = binary.BigEndian.Uint16(head[2:4])
	if len(payload) >= 4 {
		id = binary.BigEndian.Uint32(payload[0:4]) & 0x7fffffff
	}
	return typ, id, head[4], payload
}

func TestPortForwardOverWebSocket(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 20, 1)
	SeedCluster(s, time.Now())
	conn, ctx := dialSession(t, s, sessionPod+"/portforward?ports=8080", portForwardProtocol)
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	c := &spdyTestClient{t: t, nc: nc, r: bufio.NewReader(nc)}
	// Two connections to the local port, as kubectl opens them: an error stream, then a data stream.
	for i, id := range []uint32{1, 5} {
		c.synStream(id, map[string]string{"streamtype": "error", "port": "8080", "requestid": string(rune('0' + i))}, false)
		c.synStream(id+2, map[string]string{"streamtype": "data", "port": "8080", "requestid": string(rune('0' + i))}, false)
		replies := map[uint32]bool{}
		for len(replies) < 2 {
			typ, rid, _, _ := c.next()
			if typ != spdySynReply {
				t.Fatalf("frame type %d before the replies", typ)
			}
			replies[rid] = true
		}
		c.data(id+2, "GET /healthz HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", true)
		var body string
		dataDone, errDone := false, false
		for !dataDone || !errDone {
			typ, rid, flags, payload := c.next()
			if typ != 0 {
				continue
			}
			if rid == id+2 {
				body += string(payload)
				dataDone = dataDone || flags&spdyFlagFin != 0
			}
			if rid == id {
				if len(payload) > 0 {
					t.Fatalf("error stream: %q", payload)
				}
				errDone = errDone || flags&spdyFlagFin != 0
			}
		}
		if !strings.HasPrefix(body, "HTTP/1.1 200 OK") || !strings.Contains(body, "fakeapi ns-00/app-1-7c66c444db-00001:8080 GET /healthz") {
			t.Fatalf("connection %d: %q", i, body)
		}
	}
	// A ping is answered with the same id.
	c.frame([]byte{0x80, spdyVersion, 0, spdyPing, 0, 0, 0, 4}, []byte{0, 0, 0, 7})
	if typ, id, _, _ := c.next(); typ != spdyPing || id != 7 {
		t.Fatalf("ping answered with type %d id %d", typ, id)
	}
	// Cutting the sessions ends the connection, as a lost node would.
	if n := s.CutSessions(); n != 1 {
		t.Fatalf("cut %d sessions", n)
	}
	if _, err := io.ReadAll(nc); err != nil && !strings.Contains(err.Error(), "closed") && !strings.Contains(err.Error(), "EOF") {
		t.Logf("after the cut: %v", err)
	}
}
