package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	listPageSize         = 500
	watchTimeoutSeconds  = 290
	eventLineLimit       = 16 * 1024 * 1024
	listPageTimeout      = 120 * time.Second
	defaultStreamIdle    = 150 * time.Second
	defaultWatchLinger   = 2 * time.Minute
	defaultPollInterval  = 15 * time.Second
	defaultFlushInterval = 150 * time.Millisecond
	defaultMaxBackoff    = 30 * time.Second
	defaultSettled       = 10 * time.Second
	defaultWatchRetry    = 5 * time.Minute
	defaultSignInProbe   = time.Minute
	shortWatch           = time.Second // a watch that ends sooner without an event did not work (client-go's rule)
)

// Status is the state of a watch, sent to subscribers as {type:'status', ...}.
type Status struct {
	State   string // connecting | live | polling | reconnecting | error
	Message string
	Attempt int
}

// Listener receives the events of a shared watch. Methods are called with the watch's lock held and
// must return quickly (enqueue, never block) and must not call back into the watch.
type Listener interface {
	Status(Status)
	// Reset delivers the full snapshot once the first LIST completes (and to every later subscriber).
	Reset(items []Object, resourceVersion string)
	// Changes delivers coalesced upserts and the keys of deleted objects.
	Changes(upserts []Object, deletes []string)
	// Fatal reports an error after which the watch is over.
	Fatal(err error)
}

// omap is an insertion-ordered map, like a JavaScript Map.
type omap[V any] struct {
	m    map[string]omapEntry[V]
	next int
}

type omapEntry[V any] struct {
	v   V
	seq int
}

func newOmap[V any]() *omap[V] { return &omap[V]{m: map[string]omapEntry[V]{}} }

func (o *omap[V]) set(key string, v V) {
	if e, ok := o.m[key]; ok {
		o.m[key] = omapEntry[V]{v, e.seq}
		return
	}
	o.m[key] = omapEntry[V]{v, o.next}
	o.next++
}
func (o *omap[V]) get(key string) (V, bool) { e, ok := o.m[key]; return e.v, ok }
func (o *omap[V]) del(key string)           { delete(o.m, key) }
func (o *omap[V]) len() int                 { return len(o.m) }
func (o *omap[V]) clear()                   { o.m = map[string]omapEntry[V]{}; o.next = 0 }

func (o *omap[V]) keys() []string {
	type pair struct {
		k   string
		seq int
	}
	pairs := make([]pair, 0, len(o.m))
	for k, e := range o.m {
		pairs = append(pairs, pair{k, e.seq})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].seq < pairs[j].seq })
	keys := make([]string, len(pairs))
	for i, p := range pairs {
		keys[i] = p.k
	}
	return keys
}

func (o *omap[V]) values() []V {
	keys := o.keys()
	out := make([]V, len(keys))
	for i, k := range keys {
		out[i] = o.m[k].v
	}
	return out
}

// timings are the intervals the watch loop uses; tests shorten them.
type timings struct {
	StreamIdle, Linger, Poll, Flush, MaxBackoff time.Duration
	Settled                                     time.Duration // a stream open this long has recovered
	WatchRetry                                  time.Duration // how often a list polled after a 403 tries its watch again
	SignInProbe                                 time.Duration // the longest pause between two tries while a context waits for a sign-in
}

func (t timings) withDefaults() timings {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&t.StreamIdle, defaultStreamIdle)
	def(&t.Linger, defaultWatchLinger)
	def(&t.Poll, defaultPollInterval)
	def(&t.Flush, defaultFlushInterval)
	def(&t.MaxBackoff, defaultMaxBackoff)
	def(&t.Settled, defaultSettled)
	def(&t.WatchRetry, defaultWatchRetry)
	def(&t.SignInProbe, defaultSignInProbe)
	return t
}

func backoff(attempt int, max time.Duration) time.Duration {
	exp := attempt - 1
	if exp < 0 {
		exp = 0
	}
	if exp > 30 {
		exp = 30
	}
	base := time.Duration(float64(time.Second) * math.Pow(2, float64(exp)))
	if base > max {
		base = max
	}
	return time.Duration(float64(base) * (0.75 + rand.Float64()*0.5)) // #nosec G404 -- backoff jitter, not a secret
}

func isSecretTarget(t Resource) bool { return t.Group == "" && t.Name == "secrets" }

func collectionPath(t Resource, namespace string) string {
	root := "/api/" + t.Version
	if t.Group != "" {
		root = "/apis/" + t.Group + "/" + t.Version
	}
	scoped := ""
	if t.Namespaced && namespace != "" {
		scoped = "/namespaces/" + encodeURIComponent(namespace)
	}
	return root + scoped + "/" + t.Name
}

// PageListener is a Listener that can show the first list while it arrives: Begin, one Page per list
// page as soon as it is decoded (remaining is the server's remainingItemCount after that page, or 0
// when it gives none), then Synced. A listener that subscribes after Begin gets Reset as before, and a
// later list (after the watch was lost) arrives as Changes, as for every Listener.
type PageListener interface {
	Listener
	Begin()
	Page(items []Object, remaining int64)
	Synced(resourceVersion string, count int)
}

// MovedListener is a Listener that is told when the context behind its watch came to mean another
// cluster (Live.Forget): what it holds is that cluster's no more, and the new list has not arrived. A
// Listener without it gets an empty Reset instead.
type MovedListener interface {
	Listener
	Moved()
}

// listenerEntry is one subscriber; streamed is the list generation it received Begin for.
type listenerEntry struct {
	l        Listener
	streamed uint64
}

// ResourceWatch is one shared LIST + WATCH stream for a resource, namespace and selector set.
type ResourceWatch struct {
	key       string
	context   string
	target    Resource
	namespace string
	selectors []kv
	pool      *Pool
	tx        *transport
	tm        timings
	onStopped func(*ResourceWatch)
	secret    bool
	path      string
	pageSize  int // objects per list page; only the loop uses it

	// Shared with the other watches of the context (Live.Watch sets them; see signin.go).
	signIns   *signIns
	signedOut func(message string) bool // whether an error says that the credentials no longer work
	answered  func()                    // called, without the lock, when the cluster answered

	root     context.Context
	stopRoot context.CancelFunc

	mu              sync.Mutex
	listeners       map[*listenerEntry]struct{}
	items           *omap[Object]
	resourceVersion string
	synced          bool
	listGen         uint64 // counts list() calls, so a stream from a failed list is not finished by the next
	mode            string
	status          Status
	stopped         bool
	running         bool
	attempt         int
	abort           context.CancelFunc
	resyncRequested bool
	// epoch counts Forget calls: a list that began before one may hold the old cluster's objects and
	// is thrown away.
	epoch uint64
	// goneStreak counts 410s since the watch last delivered an event: the first one lists again at
	// once, a second in a row backs off like any other failure.
	goneStreak int
	// refused: the last request was answered with 401. kubectl proxy gets a new token for the next one.
	refused        bool
	polledSince    time.Time // when the watch was last refused with 403
	backingOff     bool      // in the pause before a retry
	retryNow       bool      // wake: the next such pause, or the one it is in, is skipped
	pendingUpserts *omap[Object]
	pendingDeletes *omap[struct{}]
	flushTimer     *time.Timer
	lingerTimer    *time.Timer
}

func newResourceWatch(parent context.Context, key, kubeContext string, target Resource, namespace string, selectors []kv, pool *Pool, tx *transport, tm timings, onStopped func(*ResourceWatch)) *ResourceWatch {
	root, cancel := context.WithCancel(parent)
	w := &ResourceWatch{
		key: key, context: kubeContext, target: target, namespace: namespace, selectors: selectors, pool: pool, tx: tx, tm: tm,
		onStopped: onStopped, secret: isSecretTarget(target), path: collectionPath(target, namespace),
		pageSize: listPageSize, signIns: &signIns{}, signedOut: func(string) bool { return false }, answered: func() {},
		root: root, stopRoot: cancel,
		listeners: map[*listenerEntry]struct{}{}, items: newOmap[Object](), mode: "watch",
		status:         Status{State: "connecting", Message: "Connecting to the cluster…"},
		pendingUpserts: newOmap[Object](), pendingDeletes: newOmap[struct{}](),
	}
	return w
}

// afterFunc schedules the linger expiry; tests replace it to fire the expiry at a chosen moment.
var afterFunc = func(d time.Duration, f func()) *time.Timer { return time.AfterFunc(d, f) }

func call(fn func()) {
	defer func() { _ = recover() }() // A failing subscriber must not stop the stream.
	fn()
}

// subscribe adds a listener and starts the loop when needed. It returns false when the watch has
// already stopped; the caller then creates a fresh one.
func (w *ResourceWatch) subscribe(l Listener) (func(), bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil, false
	}
	if w.lingerTimer != nil {
		w.lingerTimer.Stop()
		w.lingerTimer = nil
	}
	entry := &listenerEntry{l: l}
	w.listeners[entry] = struct{}{}
	status := w.status
	call(func() { l.Status(status) })
	if w.synced {
		items, rv := w.items.values(), w.resourceVersion
		call(func() { l.Reset(items, rv) })
	}
	if !w.running {
		w.running = true
		go w.loop()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if _, ok := w.listeners[entry]; !ok {
				return
			}
			delete(w.listeners, entry)
			if len(w.listeners) > 0 || w.stopped {
				return
			}
			w.lingerTimer = afterFunc(w.tm.Linger, w.stopIfIdle)
		})
	}, true
}

// emit calls every listener. The caller holds w.mu.
func (w *ResourceWatch) emit(fn func(Listener)) {
	for entry := range w.listeners {
		l := entry.l
		call(func() { fn(l) })
	}
}

// setStatus updates the status and tells subscribers. The caller holds w.mu.
func (w *ResourceWatch) setStatus(state, message string, attempt int) {
	if w.status.State == state && w.status.Message == message {
		return
	}
	w.status = Status{State: state, Message: message, Attempt: attempt}
	st := w.status
	w.emit(func(l Listener) { l.Status(st) })
}

func (w *ResourceWatch) resync() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	w.resyncRequested = true
	w.resourceVersion = ""
	if w.abort != nil {
		w.abort()
	}
}

// forget is Live.Forget for one watch: the objects it holds come from the cluster the context named
// before. They go at once, here and at the subscribers, and the watch starts over with a first list
// through a fresh proxy: kubectl's writes already reach the new cluster.
func (w *ResourceWatch) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	w.epoch++
	w.synced = false
	w.items = newOmap[Object]()
	w.resyncRequested = true
	w.resourceVersion = ""
	w.pendingUpserts.clear()
	w.pendingDeletes.clear()
	w.attempt, w.goneStreak, w.refused = 0, 0, false
	if w.target.hasVerb("watch") {
		w.mode = "watch"
	}
	w.setStatus("connecting", "The kubeconfig behind this context changed. Reading the list again…", 0)
	w.emit(func(l Listener) {
		if ml, ok := l.(MovedListener); ok {
			ml.Moved()
		} else {
			l.Reset(nil, "")
		}
	})
	if w.abort != nil {
		w.abort()
	}
}

// errStaleList ends a list that began before forget; the loop lists again at once.
var errStaleList = newError("The kubeconfig behind this context changed; listing again.", 503)

func (w *ResourceWatch) stop() { w.stopWhen(false) }

// stopIfIdle is the linger expiry. The timer may have fired just as a subscriber arrived (Stop then
// cannot cancel it), so the watch stops only if it still has no listener, checked under the lock.
func (w *ResourceWatch) stopIfIdle() { w.stopWhen(true) }

func (w *ResourceWatch) stopWhen(idleOnly bool) {
	w.mu.Lock()
	if w.stopped || (idleOnly && len(w.listeners) > 0) {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	if w.lingerTimer != nil {
		w.lingerTimer.Stop()
	}
	if w.flushTimer != nil {
		w.flushTimer.Stop()
		w.flushTimer = nil
	}
	w.listeners = map[*listenerEntry]struct{}{}
	w.mu.Unlock()
	w.stopRoot()
	w.signIns.leave(w)
	if w.onStopped != nil {
		w.onStopped(w)
	}
}

func (w *ResourceWatch) isStopped() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stopped
}

// newAbort returns a context for one network operation that resync, forget and stop can cancel. The
// caller holds w.mu, and has looked at resyncRequested under the same lock: a resync or forget from
// before this call had nothing to cancel.
func (w *ResourceWatch) newAbort() context.Context {
	ctx, cancel := context.WithCancel(w.root)
	w.abort = cancel
	return ctx
}

// backOff is the pause before a retry: d, or until resync, forget, stop or wake wants the watch to go
// on at once. It reports whether the whole time has passed.
func (w *ResourceWatch) backOff(d time.Duration) bool {
	w.mu.Lock()
	if w.resyncRequested || w.retryNow {
		w.retryNow = false
		w.mu.Unlock()
		return false
	}
	ctx := w.newAbort()
	w.backingOff = true
	w.mu.Unlock()
	sleep(ctx, d)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.backingOff, w.retryNow = false, false
	return ctx.Err() == nil
}

// wake ends the pause before a retry: what was in the way may be gone.
func (w *ResourceWatch) wake() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.attempt = 0
	w.retryNow = true
	if w.backingOff {
		w.abort()
	}
}

// pause sleeps for d, or until resync, forget or stop wants the watch to go on at once.
func (w *ResourceWatch) pause(d time.Duration) {
	w.mu.Lock()
	if w.resyncRequested {
		w.mu.Unlock()
		return
	}
	ctx := w.newAbort()
	w.mu.Unlock()
	sleep(ctx, d)
}

func (w *ResourceWatch) loop() {
	defer func() {
		w.mu.Lock()
		w.running = false
		w.mu.Unlock()
	}()
	for !w.isStopped() {
		err := w.cycle()
		if err == nil {
			continue
		}
		e, _ := asError(err)
		if e == nil {
			e = connectionFailure(err)
		}
		if w.isStopped() {
			return
		}
		w.mu.Lock()
		if w.resyncRequested {
			w.resyncRequested = false
			w.mu.Unlock()
			continue
		}
		if e.Gone {
			w.resourceVersion = ""
			w.goneStreak++
			if w.goneStreak < 2 {
				w.mu.Unlock()
				continue
			}
			// Expired again before the new watch delivered anything (a server whose watch cache lags
			// the one that served the list, or that refuses every watch): listing again at once would
			// hammer it, so this is a failure like any other, with backoff and a status that says so.
		}
		if e.WatchForbidden && w.mode != "poll" {
			w.mode, w.polledSince = "poll", time.Now()
			w.mu.Unlock()
			continue
		}
		if e.Fatal || (e.Unauthorized && w.refused) {
			w.setStatus("error", e.Message, 0)
			w.emit(func(l Listener) { l.Fatal(e) })
			w.mu.Unlock()
			w.stop()
			return
		}
		w.refused = e.Unauthorized
		w.attempt++
		attempt := w.attempt
		if attempt >= 3 {
			w.resourceVersion = ""
		}
		// A dropped connection usually works again when dialled, and a dropped proxy is replaced within
		// milliseconds; retry the first time quickly.
		delay := backoff(attempt, w.tm.MaxBackoff)
		if (e.ConnectionLost || e.Interrupted) && attempt == 1 {
			delay = 250 * time.Millisecond
		}
		if !e.Unauthorized && w.signedOut(e.Message) {
			w.setStatus("reconnecting", e.Message+" Waiting for you to sign in.", attempt)
			w.mu.Unlock()
			w.waitForSignIn(attempt)
		} else {
			secs := int(math.Round(delay.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.setStatus("reconnecting", fmt.Sprintf("%s Retrying in %ds.", e.Message, secs), attempt)
			w.mu.Unlock()
			w.signIns.leave(w)
			w.backOff(delay)
		}
		w.mu.Lock()
		w.resyncRequested = false
		w.mu.Unlock()
	}
}

// cycle runs one acquire, list and watch (or poll sleep). It returns nil on a normal end.
func (w *ResourceWatch) cycle() (err error) {
	// Read before the lease is taken: a forget in between leaves a lease on the old cluster's proxy.
	w.mu.Lock()
	epoch := w.epoch
	w.mu.Unlock()
	lease, err := w.pool.Acquire(w.root, w.context)
	if err != nil {
		return err
	}
	defer lease.Release()
	defer func() {
		if e, ok := asError(err); ok && e.ConnectionLost {
			lease.Invalidate()
		}
	}()
	if w.isStopped() {
		return nil
	}
	w.mu.Lock()
	needList := w.resourceVersion == "" || w.mode == "poll"
	w.mu.Unlock()
	if needList {
		if err = w.list(lease, epoch); err != nil {
			return err
		}
		w.answered()
	}
	if w.isStopped() {
		return nil
	}
	w.mu.Lock()
	poll := w.mode == "poll"
	w.mu.Unlock()
	if poll {
		w.pause(w.tm.Poll)
		w.mu.Lock()
		if w.target.hasVerb("watch") && time.Since(w.polledSince) >= w.tm.WatchRetry {
			w.mode = "watch" // from the version just listed; another 403 goes back to polling
		}
		w.mu.Unlock()
	} else if err = w.watch(lease); err != nil {
		return err
	}
	w.mu.Lock()
	w.attempt = 0
	w.goneStreak = 0
	w.mu.Unlock()
	return nil
}

func (w *ResourceWatch) selectorPairs() []kv { return append([]kv(nil), w.selectors...) }

// list reads the whole collection. epoch is the one the lease was taken in.
func (w *ResourceWatch) list(lease *Lease, epoch uint64) error {
	items := newOmap[Object]()
	token, resourceVersion := "", ""
	w.mu.Lock()
	if w.epoch != epoch {
		w.resyncRequested = true
		w.mu.Unlock()
		return errStaleList
	}
	w.resyncRequested = false // this list is the one that was asked for
	ctx := w.newAbort()
	w.listGen++
	gen, first := w.listGen, !w.synced
	w.mu.Unlock()
	for pageIndex := 0; ; pageIndex++ {
		query := w.selectorPairs()
		if token != "" {
			query = append(query, kv{"continue", token})
		}
		v, err := w.tx.requestPage(ctx, lease.BaseURL, w.path, query, &w.pageSize, reqOpts{Timeout: listPageTimeout})
		if err != nil {
			if e, ok := asError(err); ok {
				switch e.KubeStatus {
				case 401:
					e.Unauthorized = true
				case 403, 404:
					e.Fatal = true
				case 410:
					e.Gone = true
				}
			}
			return err
		}
		page := objOf(v)
		meta := objOf(page["metadata"])
		if resourceVersion == "" {
			resourceVersion = strOf(meta["resourceVersion"])
		}
		kind := strings.TrimSuffix(strOf(page["kind"]), "List")
		if kind == "" {
			kind = w.target.Kind
		}
		raws := listOf(page["items"])
		var pageItems []Object
		if first {
			pageItems = make([]Object, 0, len(raws))
		}
		for _, raw := range raws {
			item := Sanitize(listItem(page, kind, objOf(raw)), w.secret)
			items.set(ItemKey(item), item)
			if first {
				pageItems = append(pageItems, item)
			}
		}
		token = strOf(meta["continue"])
		if first {
			remaining := 0
			if token != "" {
				remaining = max(intOf(meta["remainingItemCount"]), 0)
			}
			w.streamPage(gen, epoch, pageItems, int64(remaining), pageIndex == 0)
		}
		if token == "" || w.isStopped() {
			break
		}
	}
	if w.isStopped() {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil
	}
	if w.epoch != epoch {
		w.resyncRequested = true
		return errStaleList
	}
	w.resourceVersion = resourceVersion
	w.resyncRequested, w.refused = false, false
	if !w.synced {
		w.items = items
		w.synced = true
		snapshot := items.values()
		// Listeners that saw every page of this list only need to hear it is complete.
		for entry := range w.listeners {
			l := entry.l
			if pl, ok := l.(PageListener); ok && entry.streamed == gen {
				call(func() { pl.Synced(resourceVersion, len(snapshot)) })
			} else {
				call(func() { l.Reset(snapshot, resourceVersion) })
			}
		}
	} else {
		var upserts []Object
		var deletes []string
		for _, key := range items.keys() {
			item, _ := items.get(key)
			old, ok := w.items.get(key)
			if !ok || strOf(objOf(old["metadata"])["resourceVersion"]) != strOf(objOf(item["metadata"])["resourceVersion"]) {
				upserts = append(upserts, item)
			}
		}
		for _, key := range w.items.keys() {
			if _, ok := items.get(key); !ok {
				deletes = append(deletes, key)
			}
		}
		w.items = items
		w.pendingUpserts.clear()
		w.pendingDeletes.clear()
		if len(upserts) > 0 || len(deletes) > 0 {
			w.emit(func(l Listener) { l.Changes(upserts, deletes) })
		}
	}
	if w.mode == "poll" {
		w.setStatus("polling", fmt.Sprintf("Watching is not permitted for this resource; refreshing every %ds.", int(w.tm.Poll/time.Second)), 0)
	} else {
		w.setStatus("live", "Receiving live updates", 0)
	}
	return nil
}

// streamPage hands one page of the first list to the PageListeners: the first page starts their
// stream (Begin); a listener that joined after it waits for Reset. A page read before forget is dropped.
func (w *ResourceWatch) streamPage(gen, epoch uint64, items []Object, remaining int64, begin bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped || w.synced || w.epoch != epoch {
		return
	}
	for entry := range w.listeners {
		pl, ok := entry.l.(PageListener)
		if !ok {
			continue
		}
		if begin {
			entry.streamed = gen
			call(pl.Begin)
		}
		if entry.streamed == gen {
			call(func() { pl.Page(items, remaining) })
		}
	}
}

// listItem builds `{apiVersion: page.apiVersion, kind, ...raw}`.
func listItem(page Object, kind string, raw Object) Object {
	item := make(Object, len(raw)+2)
	if v := strOf(page["apiVersion"]); v != "" {
		item["apiVersion"] = v
	}
	item["kind"] = kind
	for k, v := range raw {
		item[k] = v
	}
	return item
}

func (w *ResourceWatch) watch(lease *Lease) error {
	w.mu.Lock()
	if w.resyncRequested {
		w.mu.Unlock()
		return canceled()
	}
	rv := w.resourceVersion
	abortCtx := w.newAbort()
	w.mu.Unlock()
	// A stream that stays silent past StreamIdle is abandoned and restarted from the last version.
	var idled atomic.Bool
	ctx, cancel := context.WithCancel(abortCtx)
	defer cancel()
	idle := time.AfterFunc(w.tm.StreamIdle, func() { idled.Store(true); cancel() })
	defer idle.Stop()
	query := append([]kv{{"watch", "1"}, {"resourceVersion", rv}, {"allowWatchBookmarks", "true"}, {"timeoutSeconds", itoa(watchTimeoutSeconds)}}, w.selectorPairs()...)
	resp, err := w.tx.open(ctx, lease.BaseURL, w.path+"?"+buildQuery(query), reqOpts{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, err := readBody(ctx, resp.Body, 1024*1024)
		if err != nil {
			return err
		}
		body, ok := decodeJSON(data)
		if !ok {
			body = nil
		}
		e := statusError(resp.StatusCode, body, string(data))
		switch resp.StatusCode {
		case 410:
			e.Gone = true
		case 403:
			e.WatchForbidden = true
		case 401:
			e.Unauthorized = true
		case 404:
			e.Fatal = true
		}
		return e
	}
	w.mu.Lock()
	w.setStatus("live", "Receiving live updates", 0)
	w.refused = false
	settled := w.tm.Settled
	w.mu.Unlock()
	w.answered()
	opened := time.Now()
	defer func() {
		// A stream that held is over what broke the one before: its own end is a first failure again.
		if time.Since(opened) >= settled {
			w.mu.Lock()
			w.attempt = 0
			w.mu.Unlock()
		}
	}()

	defer w.flush()

	var buffer bytes.Buffer
	chunk := make([]byte, 64*1024)
	received := false
	for {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			received = true
			idle.Reset(w.tm.StreamIdle)
			buffer.Write(chunk[:n])
			for {
				index := bytes.IndexByte(buffer.Bytes(), '\n')
				if index < 0 {
					break
				}
				line := bytes.TrimSpace(buffer.Next(index + 1))
				if len(line) == 0 {
					continue
				}
				value, ok := decodeJSON(line)
				if !ok {
					return newError("Invalid watch event: invalid JSON", 502)
				}
				if err := w.handleEvent(objOf(value)); err != nil {
					return err
				}
			}
			if buffer.Len() > eventLineLimit {
				return newError("A watch event exceeded the size limit", 502)
			}
		}
		if readErr == nil {
			continue
		}
		switch {
		case idled.Load():
			return nil
		case abortCtx.Err() != nil:
			return canceled()
		case errors.Is(readErr, io.EOF):
			if !received && time.Since(opened) < shortWatch {
				return newError("The cluster ended the watch at once.", 502)
			}
			return nil
		case errors.Is(readErr, io.ErrUnexpectedEOF):
			e := newError("Watch stream interrupted", 502)
			e.Interrupted = true
			return e
		}
		return connectionFailure(readErr)
	}
}

func intOf(v any) int {
	switch t := v.(type) {
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case float64:
		return int(t)
	case int:
		return t
	}
	return 0
}

// handleEvent applies one watch event. A returned error ends the stream. An event that was still being
// read when resync or forget asked for a new list is dropped: its version would cancel that list, and
// after forget it is an event of another cluster.
func (w *ResourceWatch) handleEvent(event Object) error {
	typ := strOf(event["type"])
	object := objOf(event["object"])
	switch typ {
	case "BOOKMARK":
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.resyncRequested {
			return canceled()
		}
		if rv := strOf(objOf(object["metadata"])["resourceVersion"]); rv != "" {
			w.resourceVersion = rv
		}
		w.goneStreak = 0
		return nil
	case "ERROR":
		code := intOf(object["code"])
		if code == 0 {
			code = 500
		}
		e := statusError(code, object, "")
		if code == 410 {
			e.Gone = true
		}
		return e
	}
	if objOf(object["metadata"]) == nil {
		return nil
	}
	item := Sanitize(object, w.secret || strOf(object["kind"]) == "Secret")
	key := ItemKey(item)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.resyncRequested {
		return canceled()
	}
	switch typ {
	case "ADDED", "MODIFIED", "DELETED":
		w.goneStreak = 0
	}
	switch typ {
	case "ADDED", "MODIFIED":
		w.items.set(key, item)
		w.pendingDeletes.del(key)
		w.pendingUpserts.set(key, item)
	case "DELETED":
		w.items.del(key)
		w.pendingUpserts.del(key)
		w.pendingDeletes.set(key, struct{}{})
	default:
		return nil
	}
	if rv := strOf(objOf(item["metadata"])["resourceVersion"]); rv != "" {
		w.resourceVersion = rv
	}
	if w.flushTimer == nil && !w.stopped {
		w.flushTimer = time.AfterFunc(w.tm.Flush, w.flush)
	}
	return nil
}

func (w *ResourceWatch) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.flushTimer != nil {
		w.flushTimer.Stop()
		w.flushTimer = nil
	}
	if w.pendingUpserts.len() == 0 && w.pendingDeletes.len() == 0 {
		return
	}
	upserts, deletes := w.pendingUpserts.values(), w.pendingDeletes.keys()
	w.pendingUpserts.clear()
	w.pendingDeletes.clear()
	w.emit(func(l Listener) { l.Changes(upserts, deletes) })
}

// current is what the watch holds, when that is the cluster's present state: the first list is complete,
// no other is asked for (resync, Forget), and events or polls are coming in.
func (w *ResourceWatch) current() (items []any, resourceVersion string, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped || !w.synced || w.resourceVersion == "" || (w.status.State != "live" && w.status.State != "polling") {
		return nil, "", false
	}
	held := w.items.values()
	items = make([]any, len(held))
	for i, item := range held {
		items[i] = item
	}
	return items, w.resourceVersion, true
}

// snapshot is used by Stats.
func (w *ResourceWatch) snapshot() WatchStat {
	w.mu.Lock()
	defer w.mu.Unlock()
	return WatchStat{Context: w.context, Path: w.path, State: w.status.State, Listeners: len(w.listeners), Items: w.items.len()}
}

// WatchStat describes one shared watch.
type WatchStat struct {
	Context   string `json:"context"`
	Path      string `json:"path"`
	State     string `json:"state"`
	Listeners int    `json:"listeners"`
	Items     int    `json:"items"`
}
