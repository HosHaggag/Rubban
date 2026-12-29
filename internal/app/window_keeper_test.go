package app

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// madeUpClock runs timers when the test says that time passes.
type madeUpClock struct {
	now    time.Duration
	timers []*madeUpTimer
}

type madeUpTimer struct {
	at   time.Duration
	run  func()
	done bool
}

func (c *madeUpClock) after(d time.Duration, run func()) func() {
	timer := &madeUpTimer{at: c.now + d, run: run}
	c.timers = append(c.timers, timer)
	return func() { timer.done = true }
}

func (c *madeUpClock) pass(d time.Duration) {
	end := c.now + d
	for {
		var next *madeUpTimer
		for _, timer := range c.timers {
			if !timer.done && timer.at <= end && (next == nil || timer.at < next.at) {
				next = timer
			}
		}
		if next == nil {
			c.now = end
			return
		}
		c.now, next.done = next.at, true
		next.run()
	}
}

// madeUpWindow is a window on a desktop with these displays. It behaves as Windows does: maximised, it
// reports the work area and 8 pixels around it; what it is told it reports as a change; and once it
// is gone nobody may ask it anything.
type madeUpWindow struct {
	t                                *testing.T
	displays                         []Display
	bounds                           Rect // where it is when it is not maximised
	minWidth, minHeight              int
	maximised, minimised, fullscreen bool
	dragged, stubborn, gone          bool // stubborn: it does not go where it is told
	asked                            int
	told                             []string
	keeper                           *windowKeeper
}

func (w *madeUpWindow) use(what string) {
	w.t.Helper()
	w.asked++
	if w.gone {
		w.t.Errorf("a window that is gone was used: %s", what)
	}
}

func (w *madeUpWindow) display() Display {
	best, area := Display{}, -1
	for _, d := range w.displays {
		if a := overlapArea(w.bounds, d.Work); a > area {
			best, area = d, a
		}
	}
	return best
}

func (w *madeUpWindow) look() (windowLook, bool) {
	w.use("look")
	on := w.display()
	look := windowLook{Bounds: w.bounds, Maximised: w.maximised, Minimised: w.minimised, Fullscreen: w.fullscreen, Display: on, Displays: w.displays}
	if w.maximised {
		look.Bounds = Rect{X: on.Work.X - 8, Y: on.Work.Y - 8, Width: on.Work.Width + 16, Height: on.Work.Height + 16}
	}
	if w.minimised {
		look.Bounds = Rect{X: -32000, Y: -32000, Width: 160, Height: 28}
	}
	return look, !w.gone
}

func (w *madeUpWindow) setMinSize(width, height int) {
	w.use("setMinSize")
	w.minWidth, w.minHeight = width, height
}

func (w *madeUpWindow) setBounds(b Rect) {
	w.use("setBounds")
	w.told = append(w.told, "moved")
	if !w.stubborn {
		w.bounds = b
	}
	w.keeper.changed()
}

func (w *madeUpWindow) showMaximised() {
	w.use("showMaximised")
	w.told = append(w.told, "maximised")
	w.maximised = true
	w.keeper.changed()
}

func (w *madeUpWindow) held() bool { return w.dragged }

func (w *madeUpWindow) moveTo(b Rect) { w.bounds = b; w.keeper.changed() }

// started opens a window on these displays the way the shell does, with window.json in dir.
func started(t *testing.T, dir string, displays []Display, goos string, smoke bool) (*madeUpWindow, *madeUpClock) {
	t.Helper()
	saved := ReadWindowState(dir)
	plan := PlanWindow(displays, saved)
	window := &madeUpWindow{t: t, displays: displays, bounds: plan.Bounds, minWidth: plan.MinWidth, minHeight: plan.MinHeight}
	save := func(s WindowState) error { return WriteWindowState(dir, s) }
	if smoke {
		save = nil
	}
	clock := &madeUpClock{}
	window.keeper = newWindowKeeper(window, plan, save)
	window.keeper.after = clock.after
	window.keeper.start(plan, saved, goos, smoke)
	return window, clock
}

func remembered(t *testing.T, dir string) WindowState {
	t.Helper()
	s := ReadWindowState(dir)
	if s == nil {
		return WindowState{}
	}
	return *s
}

const longEnough = 5 * time.Second

func TestTheWindowOverItsLife(t *testing.T) {
	small := laptopAndMonitor[0]
	type step struct {
		do     func(w *madeUpWindow)
		wait   time.Duration // 0: long enough for everything to settle
		bounds Rect          // where the window is then
		min    [2]int
		file   WindowState // what window.json holds then
	}
	set := func(f func(w *madeUpWindow)) func(w *madeUpWindow) {
		return func(w *madeUpWindow) { f(w); w.keeper.changed() }
	}
	at := func(b Rect) WindowState { return WindowState{Version: 1, Bounds: b} }
	maximisedAt := func(b Rect) WindowState { return WindowState{Version: 1, Bounds: b, Maximised: true} }
	onLaptop, onMonitor := [2]int{540, 480}, [2]int{640, 516}
	tiny := Display{ID: "tiny", Work: Rect{0, 0, 911, 464}, Scale: 1.5, Primary: true}

	cases := []struct {
		name     string
		displays []Display
		file     *WindowState
		start    step
		steps    []step
	}{
		{"first start on a small screen, restored, then closed", []Display{small}, nil,
			step{bounds: Rect{64, 33, 1152, 605}, min: onLaptop, file: maximisedAt(Rect{64, 33, 1152, 605})},
			[]step{
				{do: set(func(w *madeUpWindow) { w.maximised = false }), bounds: Rect{64, 33, 1152, 605}, min: onLaptop, file: at(Rect{64, 33, 1152, 605})},
				{do: func(w *madeUpWindow) { w.keeper.closing(); w.gone = true }, bounds: Rect{64, 33, 1152, 605}, min: onLaptop, file: at(Rect{64, 33, 1152, 605})},
			}},
		{"a move is remembered half a second after it ended", oneDisplay(1920, 1032), nil,
			step{bounds: Rect{190, 31, 1540, 970}, min: onMonitor, file: at(Rect{190, 31, 1540, 970})},
			[]step{
				{do: func(w *madeUpWindow) { w.moveTo(Rect{10, 10, 1200, 800}) }, wait: 400 * time.Millisecond, bounds: Rect{10, 10, 1200, 800}, min: onMonitor, file: at(Rect{190, 31, 1540, 970})},
				{do: func(w *madeUpWindow) { w.moveTo(Rect{20, 20, 1200, 800}) }, wait: 400 * time.Millisecond, bounds: Rect{20, 20, 1200, 800}, min: onMonitor, file: at(Rect{190, 31, 1540, 970})},
				{do: func(w *madeUpWindow) {}, wait: 100 * time.Millisecond, bounds: Rect{20, 20, 1200, 800}, min: onMonitor, file: at(Rect{20, 20, 1200, 800})},
			}},
		{"moved from the monitor to the laptop, which it is too large for", laptopAndMonitor, &WindowState{Version: 1, Bounds: Rect{1400, -300, 1540, 970}},
			step{bounds: Rect{1400, -300, 1540, 970}, min: onMonitor, file: at(Rect{1400, -300, 1540, 970})},
			[]step{
				{do: func(w *madeUpWindow) { w.moveTo(Rect{-200, 40, 1540, 970}) }, wait: 600 * time.Millisecond, bounds: Rect{-200, 40, 1540, 970}, min: onMonitor, file: at(Rect{-200, 40, 1540, 970})},
				{do: func(w *madeUpWindow) {}, bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{0, 0, 1280, 672})},
				// There by now, so hanging over the edge is the user's own choice.
				{do: func(w *madeUpWindow) { w.moveTo(Rect{700, 300, 900, 600}) }, bounds: Rect{700, 300, 900, 600}, min: onLaptop, file: at(Rect{700, 300, 900, 600})},
			}},
		{"moved to a display it fits: only the minimum changes", []Display{tiny, {ID: "monitor", Work: Rect{911, 0, 1920, 1032}, Scale: 1}}, &WindowState{Version: 1, Bounds: Rect{1000, 60, 900, 600}},
			step{bounds: Rect{1000, 60, 900, 600}, min: onMonitor, file: at(Rect{1000, 60, 900, 600})},
			[]step{
				{do: func(w *madeUpWindow) { w.moveTo(Rect{0, 0, 900, 464}) }, bounds: Rect{0, 0, 900, 464}, min: [2]int{540, 464}, file: at(Rect{0, 0, 900, 464})},
				{do: func(w *madeUpWindow) { w.moveTo(Rect{1000, 60, 900, 464}) }, bounds: Rect{1000, 60, 900, 516}, min: onMonitor, file: at(Rect{1000, 60, 900, 516})},
			}},
		{"dropped after a long hold: left alone while it is dragged", laptopAndMonitor, &WindowState{Version: 1, Bounds: Rect{1400, -300, 1540, 970}},
			step{bounds: Rect{1400, -300, 1540, 970}, min: onMonitor, file: at(Rect{1400, -300, 1540, 970})},
			[]step{
				{do: func(w *madeUpWindow) { w.dragged = true; w.moveTo(Rect{-200, 40, 1540, 970}) }, bounds: Rect{-200, 40, 1540, 970}, min: onMonitor, file: at(Rect{-200, 40, 1540, 970})},
				{do: func(w *madeUpWindow) { w.dragged = false }, bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{0, 0, 1280, 672})},
			}},
		{"moved to the laptop maximised, then restored there", laptopAndMonitor, &WindowState{Version: 1, Bounds: Rect{1400, -300, 1540, 970}, Maximised: true},
			step{bounds: Rect{1400, -300, 1540, 970}, min: onMonitor, file: maximisedAt(Rect{1400, -300, 1540, 970})},
			[]step{
				{do: set(func(w *madeUpWindow) { w.bounds = Rect{-130, -149, 1540, 970} }), bounds: Rect{-130, -149, 1540, 970}, min: onMonitor, file: maximisedAt(Rect{-8, -8, 1296, 688})},
				{do: set(func(w *madeUpWindow) { w.maximised = false }), bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{0, 0, 1280, 672})},
			}},
		{"the scale of its screen goes up", oneDisplay(1920, 1032), &WindowState{Version: 1, Bounds: Rect{190, 31, 1540, 970}},
			step{bounds: Rect{190, 31, 1540, 970}, min: onMonitor, file: at(Rect{190, 31, 1540, 970})},
			[]step{
				{do: set(func(w *madeUpWindow) {
					w.displays = []Display{{ID: "main", Work: Rect{0, 0, 1280, 672}, Scale: 1.5, Primary: true}}
					w.bounds = Rect{126, 20, 1540, 970}
				}), bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{0, 0, 1280, 672})},
			}},
		{"the monitor is unplugged while Rubban is closed, and back the next time", []Display{small}, &WindowState{Version: 1, Bounds: Rect{1400, -300, 1540, 970}},
			step{bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{1400, -300, 1540, 970})},
			[]step{
				{do: func(w *madeUpWindow) { w.keeper.closing(); w.gone = true }, bounds: Rect{0, 0, 1280, 672}, min: onLaptop, file: at(Rect{1400, -300, 1540, 970})},
			}},
		{"closed right after a move, minimised", oneDisplay(1920, 1032), &WindowState{Version: 1, Bounds: Rect{100, 60, 1400, 900}},
			step{bounds: Rect{100, 60, 1400, 900}, min: onMonitor, file: at(Rect{100, 60, 1400, 900})},
			[]step{
				{do: func(w *madeUpWindow) { w.moveTo(Rect{200, 80, 1300, 800}) }, wait: 600 * time.Millisecond, bounds: Rect{200, 80, 1300, 800}, min: onMonitor, file: at(Rect{200, 80, 1300, 800})},
				{do: set(func(w *madeUpWindow) { w.minimised = true }), wait: time.Millisecond, bounds: Rect{200, 80, 1300, 800}, min: onMonitor, file: at(Rect{200, 80, 1300, 800})},
				{do: func(w *madeUpWindow) { w.keeper.closing(); w.gone = true }, bounds: Rect{200, 80, 1300, 800}, min: onMonitor, file: at(Rect{200, 80, 1300, 800})},
			}},
		{"on the monitor from the start", laptopAndMonitor, &WindowState{Version: 1, Bounds: Rect{1300, -340, 1700, 1000}},
			step{bounds: Rect{1300, -340, 1700, 1000}, min: onMonitor, file: at(Rect{1300, -340, 1700, 1000})}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.file != nil {
				if err := WriteWindowState(dir, *c.file); err != nil {
					t.Fatal(err)
				}
			}
			window, clock := started(t, dir, c.displays, "windows", false)
			for i, s := range append([]step{c.start}, c.steps...) {
				if s.do != nil {
					s.do(window)
				}
				if s.wait == 0 {
					s.wait = longEnough
				}
				clock.pass(s.wait)
				if window.bounds != s.bounds || window.minWidth != s.min[0] || window.minHeight != s.min[1] {
					t.Errorf("step %d: the window is at %+v with a minimum of %dx%d, want %+v and %v", i, window.bounds, window.minWidth, window.minHeight, s.bounds, s.min)
				}
				if got := remembered(t, dir); got != s.file {
					t.Errorf("step %d: window.json holds %+v, want %+v", i, got, s.file)
				}
			}
		})
	}
}

func TestClosingWritesTheLastMoveAndNobodyAsksTheWindowAfterwards(t *testing.T) {
	dir := t.TempDir()
	window, clock := started(t, dir, oneDisplay(1920, 1032), "windows", false)
	clock.pass(longEnough)
	window.moveTo(Rect{300, 100, 1200, 800})
	window.keeper.closing()
	if got := remembered(t, dir); got.Bounds != (Rect{300, 100, 1200, 800}) {
		t.Fatalf("the move just before closing was lost: %+v", got)
	}
	// The window is destroyed now. Its last events still arrive, and the shell cleans up.
	window.gone = true
	window.keeper.changed()
	window.keeper.closing()
	window.keeper.flush()
	clock.pass(longEnough)
	if got := remembered(t, dir); got.Bounds != (Rect{300, 100, 1200, 800}) {
		t.Fatalf("closing changed what was remembered: %+v", got)
	}
}

// Quit from the menu ends the app without closing the window first, on the main thread: asking the
// window from there while another call waits for the main thread would never return.
func TestQuittingWritesWhatWasLastSeenWithoutAskingTheWindow(t *testing.T) {
	dir := t.TempDir()
	window, clock := started(t, dir, oneDisplay(1920, 1032), "windows", false)
	clock.pass(longEnough)
	window.keeper.save = func(WindowState) error { return errors.New("the disk is full") }
	window.moveTo(Rect{300, 100, 1200, 800})
	clock.pass(longEnough)
	window.keeper.save = func(s WindowState) error { return WriteWindowState(dir, s) }
	window.keeper.calls.Lock() // a call to the window is under way
	defer window.keeper.calls.Unlock()
	asked := window.asked
	window.keeper.flush()
	if window.asked != asked {
		t.Error("the window was asked while the app quits")
	}
	if got := remembered(t, dir); got.Bounds != (Rect{300, 100, 1200, 800}) {
		t.Errorf("what could not be written before was not tried again: %+v", got)
	}
}

// macOS makes the window from the size of its page and knows the screens late, so the plan is made
// again once the window exists.
func TestOnMacOSTheWindowIsPlannedAgainOnceItExists(t *testing.T) {
	dir := t.TempDir()
	plan := PlanWindow(nil, nil) // the list of screens was not there yet
	screen := Display{ID: "1", Work: Rect{0, 38, 1512, 874}, Scale: 2}
	clock := &madeUpClock{}
	window := &madeUpWindow{t: t, displays: []Display{screen}, bounds: Rect{-14, 38, 1539, 997}}
	window.keeper = newWindowKeeper(window, plan, func(s WindowState) error { return WriteWindowState(dir, s) })
	window.keeper.after = clock.after
	window.keeper.start(plan, nil, "darwin", false)
	if want := (Rect{75, 81, 1361, 787}); window.bounds != want || !window.maximised || window.minWidth != 540 || window.minHeight != 480 {
		t.Fatalf("the window is at %+v (maximised %v, minimum %dx%d), want %+v and maximised", window.bounds, window.maximised, window.minWidth, window.minHeight, want)
	}
	if !slices.Equal(window.told, []string{"moved", "maximised"}) {
		t.Errorf("the window was %v: it has to have its place before it is maximised, or it restores to the wrong one", window.told)
	}
	clock.pass(longEnough)
	if got := remembered(t, dir); got != (WindowState{Version: 1, Bounds: Rect{75, 81, 1361, 787}, Maximised: true}) {
		t.Errorf("window.json holds %+v", got)
	}
}

func TestTheSmokeTestReadsWindowJSONAndNeverWritesOrShows(t *testing.T) {
	dir := t.TempDir()
	seed := WindowState{Version: 1, Bounds: Rect{-3000, -3000, 9000, 9000}, Maximised: true}
	if err := WriteWindowState(dir, seed); err != nil {
		t.Fatal(err)
	}
	window, clock := started(t, dir, oneDisplay(1024, 720), "windows", true)
	clock.pass(longEnough)
	if window.maximised {
		t.Error("maximising shows a hidden window")
	}
	report, screen, problem := window.keeper.report()
	if problem != "" || report["insideWorkArea"] != true || report["bounds"] != (Rect{0, 0, 1024, 720}) || report["maximised"] != false || report["minWidth"] != 540 || report["minHeight"] != 480 {
		t.Errorf("report %v, problem %q", report, problem)
	}
	if screen["scale"] != 1.0 || screen["workArea"] != (Rect{0, 0, 1024, 720}) {
		t.Errorf("screen %v", screen)
	}
	window.moveTo(Rect{10, -40, 900, 600})
	clock.pass(100 * time.Millisecond)
	if report, _, problem := window.keeper.report(); problem == "" || report["insideWorkArea"] != false {
		t.Errorf("a title bar above the screen passed: %v", report)
	}
	window.keeper.closing()
	if got := remembered(t, dir); got != seed {
		t.Errorf("the smoke test changed window.json to %+v", got)
	}
}

func TestAWindowThatCannotBeMadeToFitIsLeftAloneInTheEnd(t *testing.T) {
	window, clock := started(t, t.TempDir(), laptopAndMonitor[:1], "windows", false)
	window.stubborn, window.maximised = true, false
	window.told = nil
	window.moveTo(Rect{-500, 0, 1280, 672})
	clock.pass(time.Minute)
	if len(window.told) != fitTries {
		t.Errorf("the window was moved %d times in a minute, want %d", len(window.told), fitTries)
	}
}
