package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// Helpers shared by the metrics, Helm, actions, Prometheus and extras routes.

// liveReady and liveSend wrap the live-layer helpers in access.go. They are variables so tests can
// stand in for the kubectl-proxy transport, which the fake command runner cannot provide.
var liveReady = func(b *Backend) bool { return b.liveAvailable() }

var liveSend = func(b *Backend, ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error) {
	return b.liveRequest(ctx, kubeContext, method, apiPath, body, o)
}

// LiveReady reports whether the live layer is on.
func (b *Backend) LiveReady() bool { return liveReady(b) }

// LiveSend sends one request through the live layer; see LiveAPI.
func (b *Backend) LiveSend(ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error) {
	return liveSend(b, ctx, kubeContext, method, apiPath, body, o)
}

// OverrideLive replaces the live layer for tests: every Backend reports ready, and send answers
// LiveSend (a nil send keeps the real transport). It returns the function that restores the real
// one. It is for tests only; servertest.WithLive wraps it with the cleanup.
func OverrideLive(send func(ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error)) (restore func()) {
	oldReady, oldSend := liveReady, liveSend
	liveReady = func(*Backend) bool { return true }
	if send != nil {
		liveSend = func(_ *Backend, ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error) {
			return send(ctx, kubeContext, method, apiPath, body, o)
		}
	}
	return func() { liveReady, liveSend = oldReady, oldSend }
}

// backendState is the per-backend memory of these routes (kubelet failures, Prometheus providers).
type backendState struct {
	mu      sync.Mutex
	now     func() time.Time
	kubelet map[string]kubeletFailure
	prom    map[string]promCacheEntry
}

var backendStates sync.Map // *Backend -> *backendState

func (b *Backend) xstate() *backendState {
	if v, ok := backendStates.Load(b); ok {
		return v.(*backendState)
	}
	v, _ := backendStates.LoadOrStore(b, &backendState{now: time.Now, kubelet: map[string]kubeletFailure{}, prom: map[string]promCacheEntry{}})
	return v.(*backendState)
}

// TrimOutput is (stdout + stderr).trim().
func TrimOutput(res Result) string { return strings.TrimSpace(res.Stdout + res.Stderr) }

// Settled is one result of a group of concurrent commands.
type Settled struct {
	Res Result
	Err error
}

// Settle runs the thunks concurrently and returns every outcome in order (Promise.allSettled).
func Settle(thunks ...func() (Result, error)) []Settled {
	out := make([]Settled, len(thunks))
	var wg sync.WaitGroup
	for i, thunk := range thunks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := thunk()
			out[i] = Settled{res, err}
		}()
	}
	wg.Wait()
	return out
}

// liveFailure turns a non-2xx status from liveSend into the Problem the API reports.
func liveFailure(raw json.RawMessage, status int, err error) error {
	if err != nil {
		return err
	}
	if status < 400 {
		return nil
	}
	msg := fmt.Sprintf("Kubernetes API returned HTTP %d", status)
	var doc struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &doc) == nil && doc.Message != "" {
		msg = doc.Message
	}
	return apierr.New(msg, status)
}
