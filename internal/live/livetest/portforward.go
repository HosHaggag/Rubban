package livetest

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

// Port forwards the way kubectl 1.31 and later open them: a WebSocket upgrade of
// GET …/pods/<name>/portforward with the subprotocol "SPDY/3.1+portforward.k8s.io", inside which the
// client speaks SPDY/3.1 as it would to a kubelet. Per connection to the local port, kubectl opens
// an error stream and a data stream (headers streamtype, port, requestid); the data stream carries
// the bytes. Behind every port the pod answers HTTP: what ServePod put there, else a request gets
// "fakeapi <namespace>/<pod>:<port> <method> <path>".
//
// Only what kubectl uses is implemented: SYN_STREAM and SYN_REPLY, DATA with FIN, RST_STREAM, PING
// and GOAWAY. Flow control is not enforced, as the kubelet's library does not enforce it either.
var portForwardRE = regexp.MustCompile(`^/api/v1/namespaces/([^/]+)/pods/([^/]+)/portforward$`)

const portForwardProtocol = "SPDY/3.1+portforward.k8s.io"

func (s *Server) servePortForward(w http.ResponseWriter, r *http.Request, namespace, name string) {
	if r.Method == http.MethodPost {
		send(w, 400, status(400, "BadRequest", "this fake API server serves port-forward over WebSocket ("+portForwardProtocol+") only, not SPDY"))
		return
	}
	pod, _ := s.podContainers(w, namespace, name)
	if pod == nil {
		return
	}
	if phase := podPhase(pod); phase != "Running" {
		send(w, 400, status(400, "BadRequest", fmt.Sprintf("unable to upgrade connection: pod %s is not running (phase %s)", name, phase)))
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{portForwardProtocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	if conn.Subprotocol() != portForwardProtocol {
		_ = conn.Close(websocket.StatusProtocolError, "want subprotocol "+portForwardProtocol)
		return
	}
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.untrackSession(s.trackSession(cancel))
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	defer nc.Close()
	session := &spdySession{api: s, conn: nc, namespace: namespace, pod: name, streams: map[uint32]*spdyStream{}}
	go func() { <-ctx.Done(); _ = nc.Close() }()
	session.serve()
}

const (
	spdyVersion      = 3
	spdySynStream    = 1
	spdySynReply     = 2
	spdyRstStream    = 3
	spdyPing         = 6
	spdyGoAway       = 7
	spdyHeaders      = 8
	spdyFlagFin      = 0x01
	spdyMaxFrameData = 0xffffff
)

type spdySession struct {
	api            *Server
	conn           net.Conn
	namespace, pod string

	writeMu sync.Mutex
	zw      *zlib.Writer
	zbuf    bytes.Buffer

	hbuf bytes.Buffer // compressed header bytes not yet read
	zr   io.ReadCloser
	// When a header block cannot be read, kubectl's order is followed instead: per connection an
	// error stream, then a data stream.
	headersBroken bool

	mu      sync.Mutex
	streams map[uint32]*spdyStream
	pending map[string]*spdyStream // requestid -> its error stream, until the data stream comes
	nextOdd int
	srv     *http.Server // the pod's ports, started with the first data stream
	addr    string
	ports   map[string]int // client address of a backend connection -> the pod port it stands for
}

type spdyStream struct {
	id      uint32
	kind    string // "error" or "data"
	port    string
	backend net.Conn
	errorOf *spdyStream // a data stream's error stream
	closed  bool
}

func (s *spdySession) serve() {
	r := bufio.NewReader(s.conn)
	defer s.closeAll()
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return
		}
		length := int(head[5])<<16 | int(head[6])<<8 | int(head[7])
		flags := head[4]
		payload := make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}
		if head[0]&0x80 == 0 { // data frame
			s.data(binary.BigEndian.Uint32(head[0:4])&0x7fffffff, flags, payload)
			continue
		}
		switch binary.BigEndian.Uint16(head[2:4]) {
		case spdySynStream:
			if len(payload) < 10 {
				return
			}
			s.synStream(binary.BigEndian.Uint32(payload[0:4])&0x7fffffff, flags, payload[10:])
		case spdyRstStream:
			if len(payload) >= 4 {
				s.closeStream(binary.BigEndian.Uint32(payload[0:4])&0x7fffffff, false)
			}
		case spdyPing:
			s.writeControl(spdyPing, 0, payload)
		case spdyHeaders:
			if len(payload) >= 4 {
				s.readHeaders(payload[4:]) // keeps the header decompressor in step
			}
		case spdyGoAway:
			return
		}
	}
}

// readHeaders decodes one header block. All blocks of a connection share one zlib stream.
func (s *spdySession) readHeaders(block []byte) map[string]string {
	if s.headersBroken {
		return nil
	}
	s.hbuf.Write(block)
	out, err := s.decodeHeaders()
	if err != nil {
		s.headersBroken = true
		return nil
	}
	return out
}

func (s *spdySession) decodeHeaders() (map[string]string, error) {
	if s.zr == nil {
		zr, err := zlib.NewReaderDict(&s.hbuf, spdyHeaderDictionary)
		if err != nil {
			return nil, err
		}
		s.zr = zr
	}
	readU32 := func() (uint32, error) {
		var b [4]byte
		if _, err := io.ReadFull(s.zr, b[:]); err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint32(b[:]), nil
	}
	readString := func() (string, error) {
		n, err := readU32()
		if err != nil || n > 1<<16 {
			return "", errors.Join(err, errors.New("header too long"))
		}
		b := make([]byte, n)
		_, err = io.ReadFull(s.zr, b)
		return string(b), err
	}
	count, err := readU32()
	if err != nil || count > 256 {
		return nil, errors.Join(err, errors.New("too many headers"))
	}
	out := map[string]string{}
	for range count {
		name, err := readString()
		if err != nil {
			return nil, err
		}
		value, err := readString()
		if err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = value
	}
	return out, nil
}

// emptyHeaderBlock compresses a header block with no headers (what SYN_REPLY carries here).
func (s *spdySession) emptyHeaderBlock() []byte {
	if s.zw == nil {
		s.zw, _ = zlib.NewWriterLevelDict(&s.zbuf, zlib.DefaultCompression, spdyHeaderDictionary)
	}
	s.zbuf.Reset()
	_, _ = s.zw.Write([]byte{0, 0, 0, 0})
	_ = s.zw.Flush()
	return append([]byte(nil), s.zbuf.Bytes()...)
}

func (s *spdySession) synStream(id uint32, flags byte, block []byte) {
	headers := s.readHeaders(block)
	s.mu.Lock()
	st := &spdyStream{id: id}
	if headers != nil {
		st.kind, st.port = headers["streamtype"], headers["port"]
	} else {
		st.kind = map[bool]string{true: "error", false: "data"}[s.nextOdd%2 == 0]
		s.nextOdd++
	}
	if st.port == "" {
		st.port = "80"
	}
	if s.pending == nil {
		s.pending = map[string]*spdyStream{}
	}
	request := headers["requestid"]
	if st.kind == "error" {
		s.pending[request] = st
	} else if st.kind == "data" {
		st.errorOf = s.pending[request]
		delete(s.pending, request)
	}
	s.streams[id] = st
	s.mu.Unlock()

	s.writeMu.Lock()
	reply := binary.BigEndian.AppendUint32(nil, id)
	reply = append(reply, s.emptyHeaderBlock()...)
	s.writeMu.Unlock()
	s.writeControl(spdySynReply, 0, reply)

	if st.kind != "data" {
		return
	}
	port, err := strconv.Atoi(st.port)
	if err != nil || port < 1 || port > 65535 {
		s.failStream(st, fmt.Sprintf("invalid port %q", st.port))
		return
	}
	if st.backend = s.dialPod(port); st.backend == nil {
		s.failStream(st, fmt.Sprintf("error forwarding port %d to pod %s: connection refused", port, s.pod))
		return
	}
	go s.pump(st)
	if flags&spdyFlagFin != 0 {
		s.halfClose(st)
	}
}

// failStream reports an error on the data stream's error stream, the way the kubelet does.
func (s *spdySession) failStream(st *spdyStream, message string) {
	if st.errorOf != nil {
		s.writeData(st.errorOf.id, spdyFlagFin, []byte(message))
	}
	s.writeData(st.id, spdyFlagFin, nil)
}

// pump copies what the pod writes back to the client, then ends the stream and its error stream.
func (s *spdySession) pump(st *spdyStream) {
	buf := make([]byte, 32<<10)
	for {
		n, err := st.backend.Read(buf)
		if n > 0 && !s.writeData(st.id, 0, buf[:n]) {
			return
		}
		if err != nil {
			break
		}
	}
	s.writeData(st.id, spdyFlagFin, nil)
	if st.errorOf != nil {
		s.writeData(st.errorOf.id, spdyFlagFin, nil)
	}
}

func (s *spdySession) data(id uint32, flags byte, payload []byte) {
	s.mu.Lock()
	st := s.streams[id]
	s.mu.Unlock()
	if st == nil || st.backend == nil {
		return
	}
	if len(payload) > 0 {
		if _, err := st.backend.Write(payload); err != nil {
			s.closeStream(id, true)
			return
		}
	}
	if flags&spdyFlagFin != 0 {
		s.halfClose(st)
	}
}

func (s *spdySession) halfClose(st *spdyStream) {
	if tc, ok := st.backend.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
}

func (s *spdySession) closeStream(id uint32, reset bool) {
	s.mu.Lock()
	st := s.streams[id]
	delete(s.streams, id)
	s.mu.Unlock()
	if st == nil {
		return
	}
	if st.backend != nil {
		_ = st.backend.Close()
	}
	if reset {
		s.writeControl(spdyRstStream, 0, binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, id), 5)) // CANCEL
	}
}

func (s *spdySession) closeAll() {
	s.mu.Lock()
	streams := s.streams
	s.streams = map[uint32]*spdyStream{}
	s.mu.Unlock()
	for _, st := range streams {
		if st.backend != nil {
			_ = st.backend.Close()
		}
	}
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	_ = s.conn.Close()
}

func (s *spdySession) writeControl(typ uint16, flags byte, payload []byte) bool {
	frame := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint16(frame[0:2], 0x8000|spdyVersion)
	binary.BigEndian.PutUint16(frame[2:4], typ)
	frame[4] = flags
	frame[5], frame[6], frame[7] = byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload))
	return s.write(append(frame, payload...))
}

func (s *spdySession) writeData(id uint32, flags byte, payload []byte) bool {
	for {
		chunk := payload
		if len(chunk) > spdyMaxFrameData {
			chunk = chunk[:spdyMaxFrameData]
		}
		frame := binary.BigEndian.AppendUint32(make([]byte, 0, 8+len(chunk)), id&0x7fffffff)
		last := len(chunk) == len(payload)
		f := byte(0)
		if last {
			f = flags
		}
		frame = append(frame, f, byte(len(chunk)>>16), byte(len(chunk)>>8), byte(len(chunk)))
		if !s.write(append(frame, chunk...)) {
			return false
		}
		if last {
			return true
		}
		payload = payload[len(chunk):]
	}
}

func (s *spdySession) write(frame []byte) bool {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.conn.Write(frame)
	return err == nil
}

// dialPod returns a connection to the pod's port: an HTTP server on a loopback port of its own for
// this session (TCP, so the client's FIN half-closes as it would to a real pod).
func (s *spdySession) dialPod(port int) net.Conn {
	s.mu.Lock()
	if s.srv == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			s.mu.Unlock()
			return nil
		}
		s.ports = map[string]int{}
		s.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			p := s.ports[r.RemoteAddr]
			s.mu.Unlock()
			if h := s.api.podHandler(s.namespace, s.pod, p); h != nil {
				h.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "fakeapi %s/%s:%d %s %s\n", s.namespace, s.pod, p, r.Method, r.URL.Path)
		})}
		s.addr = ln.Addr().String()
		go func() { _ = s.srv.Serve(ln) }()
	}
	addr := s.addr
	s.mu.Unlock()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	s.ports[c.LocalAddr().String()] = port
	s.mu.Unlock()
	return c
}
