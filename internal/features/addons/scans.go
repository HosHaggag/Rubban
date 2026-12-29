package addons

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

const (
	scanTimeout  = 20 * time.Second // a whole scan, with the second look in one namespace
	scanKept     = 5 * time.Minute  // an answer nothing is missing from
	scanKeptPart = 30 * time.Second // an answer with a reading that failed or was refused
)

// scan is the answer about one cluster.
type scan struct {
	Found     map[string]*finding `json:"found"`
	Scope     string              `json:"scope"` // the namespace looked in, when all of them may not be listed
	Partial   bool                `json:"partial"`
	Notes     []string            `json:"notes"`
	Unread    bool                `json:"unread"` // a reading failed without being refused: another look may find more
	ScannedAt string              `json:"scannedAt"`

	everywhere bool // nothing was refused, so the answer holds whatever namespace is asked with
	retry      bool // a reading failed or was refused: worth asking again soon
}

// scanEntry is a scan that runs or has ended. The fields after done are written before it is closed;
// dropped and the lists of entries are guarded by state.mu.
type scanEntry struct {
	namespace string
	refresh   bool // Look again or a reconnect asked for it, so it read the served kinds afresh
	done      chan struct{}
	scan      *scan
	err       error
	until     time.Time // when the answer is too old
	dropped   bool      // the context name came to mean another cluster while it ran
}

func (e *scanEntry) running() bool {
	select {
	case <-e.done:
		return false
	default:
		return true
	}
}

// state is the per-Backend memory: the scans of each context. now is replaced in tests.
type state struct {
	mu    sync.Mutex
	now   func() time.Time
	scans map[string][]*scanEntry // context -> its scans, one per namespace they were asked with
}

var states sync.Map // Scanner (the *server.Backend) -> *state

func stateOf(b Scanner) *state {
	if v, ok := states.Load(b); ok {
		return v.(*state)
	}
	v, _ := states.LoadOrStore(b, &state{now: time.Now, scans: map[string][]*scanEntry{}})
	return v.(*state)
}

// forget drops what is kept for a context, and what a running scan will answer.
func (s *state) forget(kubeContext string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.scans[kubeContext] {
		e.dropped = true
	}
	delete(s.scans, kubeContext)
}

// scanOf answers from the kept scan of a context, or scans now. One scan of a context runs at a time
// and later callers wait for it. With refresh the answer is one of a scan asked for that way: what was
// under way before may have the old sign-in, or the kinds of some minutes ago. namespace is where to
// look when the sign-in may not list all of them; an answer that did not need it serves every namespace.
func scanOf(ctx context.Context, b Scanner, kubeContext, namespace string, refresh bool) (*scan, error) {
	s := stateOf(b)
	for {
		e := s.entry(ctx, b, kubeContext, namespace, refresh)
		select {
		case <-e.done:
		case <-ctx.Done():
			return nil, apierr.New("Request canceled", 499)
		}
		s.mu.Lock()
		dropped := e.dropped
		s.mu.Unlock()
		switch {
		case dropped: // it describes the cluster the name meant before
		case refresh && !e.refresh:
			continue
		case e.err != nil:
			return nil, e.err
		case e.namespace == namespace || e.scan.everywhere:
			return e.scan, nil
		}
		refresh = false // a scan that ended after this call came in is new enough
	}
}

// entry is the scan to wait for: the one that runs, else a kept one that answers this namespace, else
// one started now.
func (s *state) entry(ctx context.Context, b Scanner, kubeContext, namespace string, refresh bool) *scanEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []*scanEntry
	for _, e := range s.scans[kubeContext] {
		if e.running() {
			return e
		}
		if e.err == nil && s.now().Before(e.until) {
			kept = append(kept, e)
		}
	}
	if !refresh {
		for _, e := range kept {
			if e.namespace == namespace || e.scan.everywhere {
				return e
			}
		}
	}
	e := &scanEntry{namespace: namespace, refresh: refresh, done: make(chan struct{})}
	s.scans[kubeContext] = append(slices.DeleteFunc(kept, func(old *scanEntry) bool { return refresh || old.namespace == namespace }), e)
	go s.run(ctx, b, kubeContext, e)
	return e
}

// run scans for an entry. It outlives the request that asked for it, so that a page that goes away
// does not cost the next one the same readings again; Close ends it.
func (s *state) run(ctx context.Context, b Scanner, kubeContext string, e *scanEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scanTimeout)
	defer cancel()
	defer b.TrackRun(cancel)()
	if e.refresh {
		b.ForgetServed(kubeContext)
	}
	result, err := scanCluster(ctx, b, kubeContext, e.namespace)
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.scan, e.err = result, err; err == nil {
		now := s.now()
		result.ScannedAt = now.UTC().Format(time.RFC3339)
		if e.until = now.Add(scanKept); result.retry {
			e.until = now.Add(scanKeptPart)
		}
	}
	close(e.done)
}

// Found lists the add-ons a cluster runs with the namespaces they were found in, from the kept scan or
// a new one. It is nil, not empty, when the scan did not come through.
func Found(ctx context.Context, b Scanner, kubeContext, namespace string) map[string][]string {
	result, err := scanOf(ctx, b, kubeContext, namespace, false)
	if err != nil {
		return nil
	}
	out := map[string][]string{}
	for id, f := range result.Found {
		out[id] = f.Namespaces
	}
	return out
}

func routeScan(b Scanner, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	if namespace == "*" {
		namespace = ""
	}
	return scanOf(q.Ctx, b, kubeContext, namespace, q.Query["refresh"] == "1")
}

func init() {
	server.RegisterHooks(server.Hooks{Forget: func(b *server.Backend, kubeContext string) { stateOf(b).forget(kubeContext) }})
}
