package server

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/coder/websocket"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/validate"
)

const (
	watchChunk    = 250
	watchQueueMax = 5000
)

// watchSession is one /api/watch socket. Messages are queued and written one at a time, so a large
// initial list applies socket backpressure instead of buffering unboundedly; more than watchQueueMax
// queued messages means the client cannot keep up and the socket is terminated.
type watchSession struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	mu               sync.Mutex
	queue            []any
	notify           chan struct{}
	closed           bool
	closeWhenDrained bool
}

func (s *watchSession) send(message any) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if len(s.queue) > watchQueueMax {
		s.closed = true
		s.queue = nil
		s.mu.Unlock()
		_ = s.conn.CloseNow()
		s.cancel()
		return
	}
	s.queue = append(s.queue, message)
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// end sends a final message; the socket closes once the queue has drained.
func (s *watchSession) end(message any) {
	s.send(message)
	s.mu.Lock()
	s.closeWhenDrained = true
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *watchSession) markClosed() {
	s.mu.Lock()
	s.closed = true
	s.queue = nil
	s.mu.Unlock()
}

func isClosed(s *watchSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// A writer keeps its encode buffer between messages; one larger than this is let go afterwards so
// an idle session does not pin the memory of its largest snapshot chunk.
const writerBufferKeep = 4 << 20

// writer sends queued messages, one in flight at a time.
func (s *watchSession) writer() {
	var buf []byte
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if len(s.queue) == 0 {
			if s.closeWhenDrained {
				s.closed = true
				s.mu.Unlock()
				_ = s.conn.Close(websocket.StatusNormalClosure, "Watch ended")
				s.cancel()
				return
			}
			s.mu.Unlock()
			select {
			case <-s.notify:
			case <-s.ctx.Done():
				return
			}
			continue
		}
		next := s.queue[0]
		s.queue[0] = nil
		s.queue = s.queue[1:]
		s.mu.Unlock()
		data, err := appendMessage(buf, next)
		if err == nil {
			err = s.conn.Write(s.ctx, websocket.MessageText, data)
		}
		if cap(data) <= writerBufferKeep {
			buf = data
		} else {
			buf = nil
		}
		if err != nil {
			s.markClosed()
			_ = s.conn.CloseNow()
			s.cancel()
			return
		}
	}
}

// watchListener adapts a live watch to the socket protocol.
type watchListener struct {
	s       *watchSession
	b       *Backend
	context string
}

func (l watchListener) Status(st live.Status) {
	m := kobj.Obj{"type": "status", "state": st.State, "message": st.Message}
	if st.Attempt > 0 {
		m["attempt"] = st.Attempt
	}
	// A watch that lost its credentials says so here and nowhere else. The message may be an old one, of
	// a watch another view keeps open; the next request that works takes the mark away again.
	if st.State == "reconnecting" {
		if failure, ok := classifyAuthFailure(st.Message); ok {
			l.b.noteAuthFailure(l.context, failure)
		}
	}
	l.s.send(m)
}

func chunked(items []live.Object) [][]live.Object {
	var parts [][]live.Object
	for i := 0; i < len(items); i += watchChunk {
		end := i + watchChunk
		if end > len(items) {
			end = len(items)
		}
		parts = append(parts, items[i:end])
	}
	return parts
}

// Reset may come from what the watch holds already, so it says nothing about the credentials.
func (l watchListener) Reset(items []live.Object, resourceVersion string) {
	l.s.send(kobj.Obj{"type": "reset"})
	for _, part := range chunked(items) {
		l.s.send(kobj.Obj{"type": "items", "items": part})
	}
	l.s.send(kobj.Obj{"type": "synced", "resourceVersion": resourceVersion, "count": len(items)})
}

// Begin, Page and Synced stream the first list as it arrives (live.PageListener): the same reset,
// items… and synced messages as Reset, sent page by page, the last chunk of a page saying how many
// items the server still has to send.
func (l watchListener) Begin() {
	l.b.ClearAuth(l.context)
	l.s.send(kobj.Obj{"type": "reset"})
}

func (l watchListener) Page(items []live.Object, remaining int64) {
	parts := chunked(items)
	for i, part := range parts {
		m := kobj.Obj{"type": "items", "items": part}
		if i == len(parts)-1 && remaining > 0 {
			m["remaining"] = remaining
		}
		l.s.send(m)
	}
}

func (l watchListener) Synced(resourceVersion string, count int) {
	l.s.send(kobj.Obj{"type": "synced", "resourceVersion": resourceVersion, "count": count})
}

// Moved says that the context came to mean another cluster: the page lets go of the objects it holds
// before the new cluster's list follows, as reset, items… and synced.
func (l watchListener) Moved() { l.s.send(kobj.Obj{"type": "moved"}) }

func (l watchListener) Changes(upserts []live.Object, deletes []string) {
	parts := chunked(upserts)
	if len(parts) == 0 {
		parts = append(parts, []live.Object{})
	}
	if deletes == nil {
		deletes = []string{}
	}
	for i, part := range parts {
		d := []string{}
		if i == 0 {
			d = deletes
		}
		l.s.send(kobj.Obj{"type": "changes", "upserts": part, "deletes": d})
	}
}

func (l watchListener) Fatal(err error) { l.s.end(l.b.watchError(err, 502, l.context)) }

// watchError is the final message of a failed watch; credential failures carry code and plugin and
// mark the context as expired.
func (b *Backend) watchError(err error, fallbackStatus int, kubeContext string) kobj.Obj {
	err = b.TagCredentials(LiveProblem(err), kubeContext)
	status := apierr.StatusOf(err)
	if status == 500 {
		status = fallbackStatus
	}
	msg := kobj.Obj{"type": "error", "error": apierr.ShortError(err), "status": status}
	var p *apierr.Problem
	if errors.As(err, &p) && p.Code != "" {
		msg["code"] = p.Code
		if p.Plugin != "" {
			msg["plugin"] = p.Plugin
		}
	}
	return msg
}

// serveWatch streams a resource: {type:'status'|'reset'|'items'|'synced'|'changes'|'moved'|'auth'|'error'|'unavailable'}.
func (b *Backend) serveWatch(w http.ResponseWriter, r *http.Request) {
	conn, err := b.AcceptWS(w, r)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &watchSession{conn: conn, ctx: ctx, cancel: cancel, notify: make(chan struct{}, 1)}
	go s.writer()

	var unsubscribe func()
	var unsubMu sync.Mutex
	defer func() {
		b.unfollowAuth(s)
		s.markClosed()
		unsubMu.Lock()
		if unsubscribe != nil {
			unsubscribe()
			unsubscribe = nil
		}
		unsubMu.Unlock()
	}()

	if b.live == nil {
		s.end(kobj.Obj{"type": "unavailable", "message": "Live updates are not available in this mode; showing a snapshot."})
	} else if err := b.startWatch(ctx, s, r, func(stop func()) {
		unsubMu.Lock()
		defer unsubMu.Unlock()
		if isClosed(s) {
			stop()
			return
		}
		unsubscribe = stop
	}); err != nil {
		s.end(b.watchError(err, 400, r.URL.Query().Get("context")))
	}
	if b.live != nil {
		go func() {
			select {
			case <-b.live.Done():
				_ = conn.CloseNow()
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	// Client messages are ignored; reading drives close detection.
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
	}
}

// startWatch validates the request and subscribes asynchronously (discovery may take a moment).
func (b *Backend) startWatch(ctx context.Context, s *watchSession, r *http.Request, attach func(stop func())) error {
	query := r.URL.Query()
	get := func(key string) any {
		if v, ok := query[key]; ok && len(v) > 0 {
			return v[len(v)-1]
		}
		return nil
	}
	kubeContext, err := validate.Text(get("context"), "context")
	if err != nil {
		return err
	}
	resource, err := validate.Resource(get("resource"))
	if err != nil {
		return err
	}
	namespace, err := validate.Namespace(get("namespace"), true)
	if err != nil {
		return err
	}
	var opts live.WatchOptions
	opts.Resync = query.Get("resync") == "1"
	if query.Get("labelSelector") != "" {
		if opts.LabelSelector, err = validate.Selector(query.Get("labelSelector"), "label selector"); err != nil {
			return err
		}
	}
	if query.Get("fieldSelector") != "" {
		if opts.FieldSelector, err = validate.Selector(query.Get("fieldSelector"), "field selector"); err != nil {
			return err
		}
	}
	b.followAuth(s, kubeContext)
	go func() {
		stop, err := b.live.Watch(ctx, kubeContext, resource, namespace, watchListener{s: s, b: b, context: kubeContext}, opts)
		if err != nil {
			if ctx.Err() == nil {
				s.end(b.watchError(err, 502, kubeContext))
			}
			return
		}
		attach(stop)
	}()
	return nil
}
