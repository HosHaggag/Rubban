package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/HosHaggag/rubban/internal/logging"
	"github.com/HosHaggag/rubban/internal/updater"
)

// updaterAdapter lets the desktop shell drive internal/updater through the Updates interface and
// fans state changes out to every page subscribed over /api/desktop/events.
type updaterAdapter struct {
	u    *updater.Updater
	mu   sync.Mutex
	subs map[int]func(any)
	next int
	// Checks and downloads belong to the app, not to the request that asked for them: the browser drops
	// that request when the page reloads. Only Stop ends them.
	ctx    context.Context
	cancel context.CancelFunc
}

// newUpdaterAdapter builds the updater. quit asks the shell to exit once the install helper runs.
func newUpdaterAdapter(dataDir, version, exe string, packaged bool, log *logging.Logger, quit func()) *updaterAdapter {
	return adaptUpdater(updater.Config{
		DataDir:        dataDir,
		CurrentVersion: version,
		IsPackaged:     packaged,
		Installed:      runtime.GOOS == "windows" && Installed(exe),
		ExecPath:       exe,
		Log:            log,
		Quit:           quit,
		GetPreferences: func(context.Context) (map[string]any, error) {
			data, err := os.ReadFile(filepath.Join(dataDir, "preferences.json"))
			if err != nil {
				return map[string]any{}, nil
			}
			var prefs map[string]any
			if json.Unmarshal(data, &prefs) != nil || prefs == nil {
				return map[string]any{}, nil
			}
			return prefs, nil
		},
	})
}

func adaptUpdater(cfg updater.Config) *updaterAdapter {
	a := &updaterAdapter{subs: map[int]func(any){}}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	cfg.OnState = a.broadcast
	a.u = updater.New(cfg)
	return a
}

func (a *updaterAdapter) broadcast(s updater.State) {
	a.mu.Lock()
	fns := make([]func(any), 0, len(a.subs))
	for _, f := range a.subs {
		fns = append(fns, f)
	}
	a.mu.Unlock()
	for _, f := range fns {
		f(s)
	}
}

func (a *updaterAdapter) State() any { return a.u.State() }
func (a *updaterAdapter) Summary() UpdateSummary {
	s := a.u.State()
	return UpdateSummary{Status: s.Status, Current: s.Current, Latest: s.Latest, Error: s.Error, Disabled: s.Disabled}
}
func (a *updaterAdapter) Check(context.Context) any { return a.u.Check(a.ctx) }

// Download returns at once; progress and outcome reach the page as state changes, failures in the
// state's error field.
func (a *updaterAdapter) Download(context.Context) any {
	go func() { _, _ = a.u.Download(a.ctx) }()
	return a.u.State()
}
func (a *updaterAdapter) Install(context.Context) (any, error) { return a.u.Install() }
func (a *updaterAdapter) Dismiss() any                         { return a.u.DismissResult() }
func (a *updaterAdapter) Start()                               { a.u.Start() }
func (a *updaterAdapter) Stop()                                { a.cancel(); a.u.Stop() }
func (a *updaterAdapter) Subscribe(fn func(any)) func() {
	a.mu.Lock()
	id := a.next
	a.next++
	a.subs[id] = fn
	a.mu.Unlock()
	return func() { a.mu.Lock(); delete(a.subs, id); a.mu.Unlock() }
}
