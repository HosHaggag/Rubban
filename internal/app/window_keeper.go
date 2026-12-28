package app

import (
	"sync"
	"time"
)

const (
	captureDelay = 500 * time.Millisecond // how long the window rests before its place is remembered
	fitDelay     = 700 * time.Millisecond // how long it rests before it is made to fit the display it is on
	fitTries     = 5                      // a window that never fits is left alone after this many attempts
)

// windowLook is one look at the window, everything read at the same moment.
type windowLook struct {
	Bounds                           Rect
	Maximised, Minimised, Fullscreen bool
	Display                          Display // the one most of the window is on
	Displays                         []Display
}

func (l windowLook) normal() bool { return !l.Maximised && !l.Minimised && !l.Fullscreen }

// appWindow is the window as the keeper needs it: the toolkit's in the shell, a made-up one in the
// tests. Its methods wait for the main thread.
type appWindow interface {
	look() (windowLook, bool) // false when the window is gone
	setMinSize(width, height int)
	setBounds(bounds Rect)
	showMaximised()
	held() bool // whether the user is dragging it right now, where that can be told
}

// windowKeeper looks after the window while it is open. It remembers where the window is, and when
// the window has come to another display, or its display became smaller, it sets the minimum size for
// that one and brings back a window that no longer fits. The shell tells it that something changed;
// it acts once the window has come to rest.
type windowKeeper struct {
	window appWindow
	save   func(WindowState) error // nil: nothing is written (the smoke test)
	after  func(time.Duration, func()) (stop func())

	// calls is held while the window is asked or told something. The main thread must never wait for
	// it: whoever holds it is waiting for the main thread.
	calls sync.Mutex
	tries int // under calls: how often the window was moved without being seen to fit

	mu                  sync.Mutex // never held during a call to the window
	state, written      WindowState
	display             Display // the one the minimum size was set for; none until the window has rested
	minWidth, minHeight int
	stopCapture         func()
	stopFit             func()
	closed              bool
}

func nothing() {}

// newWindowKeeper takes over a window that was made from plan.
func newWindowKeeper(window appWindow, plan WindowPlan, save func(WindowState) error) *windowKeeper {
	return &windowKeeper{window: window, save: save, minWidth: plan.MinWidth, minHeight: plan.MinHeight,
		state:       WindowState{Version: windowStateVersion, Bounds: plan.Bounds, Maximised: plan.Maximised},
		stopCapture: nothing, stopFit: nothing,
		after: func(d time.Duration, f func()) func() { t := time.AfterFunc(d, f); return func() { t.Stop() } }}
}

// start finishes what the options of a new window cannot say. On macOS the toolkit takes their size
// as the size of the page, without the title bar, and there, as whenever no screen was known in
// time, the window is planned again now that it can say which screen it is on. Maximising comes last
// and never for a hidden window, which it would show.
func (k *windowKeeper) start(plan WindowPlan, saved *WindowState, goos string, hidden bool) {
	k.calls.Lock()
	if goos == "darwin" || !plan.Positioned {
		if look, ok := k.window.look(); ok {
			displays := look.Displays
			if len(displays) == 0 {
				displays = []Display{look.Display}
			}
			if again := PlanWindow(displays, saved); again.Positioned {
				plan = again
				k.window.setMinSize(plan.MinWidth, plan.MinHeight)
				k.window.setBounds(plan.Bounds)
			}
		}
	}
	if plan.Maximised && !hidden {
		k.window.showMaximised()
	}
	k.mu.Lock()
	k.state = WindowState{Version: windowStateVersion, Bounds: plan.Bounds, Maximised: plan.Maximised}
	k.minWidth, k.minHeight = plan.MinWidth, plan.MinHeight
	if saved != nil {
		// The window as it was opened is nothing new: a laptop started once without its monitor still
		// knows the place on that monitor, unless the window is moved here.
		k.written = k.state
	}
	k.mu.Unlock()
	k.calls.Unlock()
	k.changed() // looks once at how the system placed it
}

// changed is called for every event that may have moved, resized or restored the window.
func (k *windowKeeper) changed() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	k.stopCapture()
	k.stopFit()
	k.stopCapture, k.stopFit = k.after(captureDelay, k.capture), k.after(fitDelay, k.fit)
}

func (k *windowKeeper) isClosed() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.closed
}

// capture remembers where the window is.
func (k *windowKeeper) capture() {
	k.calls.Lock()
	defer k.calls.Unlock()
	if !k.isClosed() {
		k.captureNow()
	}
}

func (k *windowKeeper) captureNow() {
	look, ok := k.window.look()
	if !ok {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.state = NextWindowState(k.state, look.Bounds, look.Maximised, look.Minimised, look.Fullscreen)
	k.write()
}

// write is called with mu held.
func (k *windowKeeper) write() {
	if k.save != nil && k.state != k.written && k.save(k.state) == nil {
		k.written = k.state
	}
}

// fit sets the minimum size for a display the window has come to and brings the window into view
// there. A maximised window needs neither until it is restored, which is another change.
func (k *windowKeeper) fit() {
	k.calls.Lock()
	defer k.calls.Unlock()
	if k.isClosed() {
		return
	}
	if k.window.held() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if !k.closed {
			k.stopFit()
			k.stopFit = k.after(fitDelay, k.fit)
		}
		return
	}
	look, ok := k.window.look()
	if !ok || !look.normal() || !look.Display.usable() {
		return
	}
	k.mu.Lock()
	settled := k.display.same(look.Display)
	k.mu.Unlock()
	if settled {
		return
	}
	fit := FitWindow(look.Bounds, look.Display, look.Displays)
	k.window.setMinSize(fit.MinWidth, fit.MinHeight)
	// Moving the window is a change like any other and leads here again, so the display counts as
	// settled only once the window was seen to fit it: a drag that was still going on when the window
	// was moved puts it back where it was.
	move := fit.Move && k.tries < fitTries
	k.mu.Lock()
	k.minWidth, k.minHeight = fit.MinWidth, fit.MinHeight
	if !move {
		k.display = look.Display
	}
	k.mu.Unlock()
	if !move {
		k.tries = 0
		return
	}
	k.tries++
	k.window.setBounds(fit.Bounds)
}

// closing is called when the window is about to close, the last moment it can be asked. What it says
// is written at once, and nothing asks it again.
func (k *windowKeeper) closing() {
	k.calls.Lock()
	defer k.calls.Unlock()
	if !k.isClosed() {
		k.captureNow()
		k.flush()
	}
}

// flush writes what was last seen and ends the keeper, without a word to the window: it may be gone,
// and the caller may be the main thread.
func (k *windowKeeper) flush() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	k.closed = true
	k.stopCapture()
	k.stopFit()
	k.write()
}

// report is what the smoke test says about the window, and what is wrong with it ("" for nothing).
func (k *windowKeeper) report() (window, screen map[string]any, problem string) {
	k.calls.Lock()
	defer k.calls.Unlock()
	look, ok := k.window.look()
	if !ok {
		return nil, nil, "the window could not be measured"
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	inside := look.Bounds.Inside(look.Display.Work)
	window = map[string]any{"bounds": look.Bounds, "maximised": look.Maximised, "minWidth": k.minWidth, "minHeight": k.minHeight, "insideWorkArea": inside}
	screen = map[string]any{"scale": look.Display.Scale, "workArea": look.Display.Work}
	if !inside && look.Display.usable() {
		problem = "the window is not inside the work area of its screen"
	}
	return window, screen, problem
}
