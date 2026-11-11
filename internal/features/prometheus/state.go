package prometheus

import (
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
)

// deps is what these routes need from the Backend: cluster reads, the saved preferences, and the
// live layer's readiness. Tests may pass a fake; init() passes the real Backend.
type deps interface {
	server.Cluster
	server.Preferences
	server.LiveAPI
}

// state is the per-Backend memory of these routes: kubelets that failed recently and the detected
// Prometheus provider per context. now is replaced in tests to age the entries.
type state struct {
	mu      sync.Mutex
	now     func() time.Time
	kubelet map[string]kubeletFailure
	prom    map[string]promCacheEntry
}

var states sync.Map // deps (the *server.Backend) -> *state

// stateOf returns the state of one Backend, created on first use. The map is keyed by the Backend
// itself, so a fake in a test gets its own entry too.
func stateOf(b deps) *state {
	if v, ok := states.Load(b); ok {
		return v.(*state)
	}
	v, _ := states.LoadOrStore(b, &state{now: time.Now, kubelet: map[string]kubeletFailure{}, prom: map[string]promCacheEntry{}})
	return v.(*state)
}
