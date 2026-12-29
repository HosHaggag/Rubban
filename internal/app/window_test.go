package app

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func oneDisplay(width, height int) []Display {
	return []Display{{ID: "main", Work: Rect{0, 0, width, height}, Scale: 1, Primary: true}}
}

// What the toolkit reports as the work area of screens the window did not fit on, with the Windows 11
// taskbar at the bottom.
var smallScreens = map[string]Rect{
	"1366x768 at 100%":  {0, 0, 1366, 720},
	"1920x1080 at 125%": {0, 0, 1536, 816},
	"1920x1080 at 150%": {0, 0, 1280, 672},
	"1280x800 at 100%":  {0, 0, 1280, 752},
	"1920x1080 at 175%": {0, 0, 1097, 569},
	"1366x768 at 125%":  {0, 0, 1093, 566},
	"1366x768 at 150%":  {0, 0, 911, 464},
}

func TestAFirstStartOnASmallScreenIsMaximisedAndFits(t *testing.T) {
	for name, work := range smallScreens {
		p := PlanWindow(oneDisplay(work.Width, work.Height), nil)
		if !p.Maximised || !p.Positioned || p.Restored {
			t.Errorf("%s: plan %+v, want maximised and positioned", name, p)
		}
		if !p.Bounds.Inside(work) {
			t.Errorf("%s: the window restores to %+v, not inside %+v", name, p.Bounds, work)
		}
		if p.Bounds.Width >= work.Width {
			t.Errorf("%s: restored, the window should be smaller than the screen: %+v", name, p.Bounds)
		}
		if p.MinWidth > work.Width || p.MinHeight > work.Height || p.Bounds.Width < p.MinWidth || p.Bounds.Height < p.MinHeight {
			t.Errorf("%s: minimum %dx%d against bounds %+v and work area %+v", name, p.MinWidth, p.MinHeight, p.Bounds, work)
		}
	}
}

func TestAFirstStartOnARoomyScreenKeepsTheDefaultSize(t *testing.T) {
	p := PlanWindow(oneDisplay(1920, 1032), nil)
	want := Rect{190, 31, 1540, 970}
	if p.Bounds != want || p.Maximised {
		t.Fatalf("plan %+v, want bounds %+v", p, want)
	}
}

// Snapped to a half or a third of the width and half of the height, a window has to get that small:
// one that may not is wider than its place and hangs over the right edge, with its buttons.
func TestTheMinimumLeavesRoomToSnapTheWindow(t *testing.T) {
	for _, c := range []struct {
		name                          string
		width, height                 int // the work area
		minWidth, minHeight           int
		halves, thirds, halfTheHeight bool // what it can be snapped to
	}{
		{"3840x2160 at 100%", 3840, 2112, 800, 560, true, true, true},
		{"2560x1440 at 100%", 2560, 1392, 800, 560, true, true, true},
		{"1920x1080 at 100%", 1920, 1032, 640, 516, true, true, true},
		{"1920x1080 at 125%", 1536, 816, 540, 480, true, false, false},
		{"1366x768 at 100%", 1366, 720, 540, 480, true, false, false},
		{"1920x1080 at 150%", 1280, 672, 540, 480, true, false, false},
		{"1920x1080 at 175%", 1097, 569, 540, 480, true, false, false},
		{"1366x768 at 150%", 911, 464, 540, 464, false, false, false},
		{"smaller than any window", 500, 400, 500, 400, false, false, false},
	} {
		width, height := minimumOn(Rect{0, 0, c.width, c.height})
		if width != c.minWidth || height != c.minHeight {
			t.Errorf("%s: minimum %dx%d, want %dx%d", c.name, width, height, c.minWidth, c.minHeight)
		}
		if halves, thirds, half := width <= c.width/2, width <= c.width/3, height <= c.height/2; halves != c.halves || thirds != c.thirds || half != c.halfTheHeight {
			t.Errorf("%s: fits a half %v, a third %v, half of the height %v", c.name, halves, thirds, half)
		}
	}
}

// A laptop panel at 150 % with a monitor right of it, and a monitor left of the primary one: the
// coordinates are what the toolkit computes for them.
var (
	laptopAndMonitor = []Display{
		{ID: "laptop", Work: Rect{0, 0, 1280, 672}, Scale: 1.5, Primary: true},
		{ID: "monitor", Work: Rect{1280, -360, 1920, 1032}, Scale: 1},
	}
	monitorOnTheLeft = []Display{
		{ID: "primary", Work: Rect{0, 0, 1536, 816}, Scale: 1.25, Primary: true},
		{ID: "left", Work: Rect{-1920, -216, 1920, 1032}, Scale: 1},
	}
)

func TestALaterStartUsesTheRememberedPlace(t *testing.T) {
	at := func(x, y, width, height int, maximised bool) *WindowState {
		return &WindowState{Version: 1, Bounds: Rect{x, y, width, height}, Maximised: maximised}
	}
	cases := []struct {
		name     string
		displays []Display
		saved    *WindowState
		want     WindowPlan
	}{
		{"kept as it was", oneDisplay(1920, 1032), at(100, 60, 1400, 900, false),
			WindowPlan{Bounds: Rect{100, 60, 1400, 900}, Display: "main", Restored: true}},
		{"larger than the screen now: cut to it", oneDisplay(1280, 672), at(190, 31, 1540, 970, false),
			WindowPlan{Bounds: Rect{0, 0, 1280, 672}, Display: "main", Restored: true}},
		{"title bar above the top: pulled down", oneDisplay(1366, 720), at(-8, -32, 1200, 700, false),
			WindowPlan{Bounds: Rect{0, 0, 1200, 700}, Display: "main", Restored: true}},
		{"hanging off the right and the bottom: pulled in", oneDisplay(1920, 1032), at(1500, 700, 1000, 600, false),
			WindowPlan{Bounds: Rect{920, 432, 1000, 600}, Display: "main", Restored: true}},
		{"on the second monitor: stays there", laptopAndMonitor, at(1500, 40, 1540, 970, false),
			WindowPlan{Bounds: Rect{1500, -298, 1540, 970}, Display: "monitor", Restored: true}},
		{"second monitor unplugged: centred on the one left, cut to it", laptopAndMonitor[:1], at(1500, 40, 1540, 970, false),
			WindowPlan{Bounds: Rect{0, 0, 1280, 672}, Display: "laptop"}},
		{"a monitor left of the primary one has negative coordinates", monitorOnTheLeft, at(-1800, -100, 1500, 900, false),
			WindowPlan{Bounds: Rect{-1800, -100, 1500, 900}, Display: "left", Restored: true}},
		{"across two monitors: goes to the one that shows most of it", monitorOnTheLeft, at(-300, 100, 1000, 600, false),
			WindowPlan{Bounds: Rect{0, 100, 1000, 600}, Display: "primary", Restored: true}},
		{"was maximised: maximised again, with the same place to restore to", oneDisplay(1536, 816), at(60, 40, 1200, 700, true),
			WindowPlan{Bounds: Rect{60, 40, 1200, 700}, Maximised: true, Display: "main", Restored: true}},
		{"far away: centred, the size kept", oneDisplay(1920, 1032), at(50000, 50000, 1000, 700, false),
			WindowPlan{Bounds: Rect{460, 166, 1000, 700}, Display: "main"}},
		{"smaller than the minimum: grown to it", oneDisplay(1920, 1032), at(10, 10, 300, 200, false),
			WindowPlan{Bounds: Rect{10, 10, 640, 516}, Display: "main", Restored: true}},
		{"snapped to the left half: the invisible frame no longer hangs over the edge", oneDisplay(1920, 1032), at(-7, 0, 974, 1039, false),
			WindowPlan{Bounds: Rect{0, 0, 974, 1032}, Display: "main", Restored: true}},
	}
	for _, c := range cases {
		c.want.Positioned = true
		for _, d := range c.displays {
			if d.ID == c.want.Display {
				c.want.MinWidth, c.want.MinHeight = minimumOn(d.Work)
			}
		}
		if got := PlanWindow(c.displays, c.saved); got != c.want {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}

func TestARememberedPlaceThatMakesNoSenseIsAFirstStart(t *testing.T) {
	fresh := PlanWindow(oneDisplay(1920, 1032), nil)
	for _, bad := range []*WindowState{
		{Version: 0, Bounds: Rect{10, 10, 1000, 700}},
		{Version: 2, Bounds: Rect{10, 10, 1000, 700}},
		{Version: 1, Bounds: Rect{10, 10, 0, 0}},
		{Version: 1, Bounds: Rect{10, 10, -500, 700}},
		{Version: 1, Bounds: Rect{10, 10, 900000, 700}},
		{Version: 1, Bounds: Rect{-32000000, -32000000, 1000, 700}},
	} {
		if got := PlanWindow(oneDisplay(1920, 1032), bad); got != fresh {
			t.Errorf("%+v was used: %+v", *bad, got)
		}
	}
}

func TestWithNoScreenKnownTheSystemPlacesTheWindow(t *testing.T) {
	p := PlanWindow(nil, nil)
	if p.Positioned || p.Maximised || p.Bounds.Width != 1540 || p.Bounds.Height != 970 {
		t.Fatalf("plan %+v", p)
	}
	if p = PlanWindow([]Display{{ID: "broken", Primary: true}}, nil); p.Positioned {
		t.Fatalf("a screen without a work area was used: %+v", p)
	}
}

// Whatever the screens are and whatever the file says, the window opens inside one work area and can
// be made to fit it.
func TestThePlanAlwaysFits(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 200000; i++ {
		var displays []Display
		x := -r.Intn(3000)
		for n := 1 + r.Intn(3); n > 0; n-- {
			width, height := 640+r.Intn(3200), 400+r.Intn(1800)
			displays = append(displays, Display{ID: string(rune('a' + n)), Work: Rect{x, r.Intn(600) - 300, width, height}, Primary: n == 1})
			x += width
		}
		var saved *WindowState
		if r.Intn(4) > 0 {
			saved = &WindowState{Version: 1 + r.Intn(8)/7, Maximised: r.Intn(2) == 0,
				Bounds: Rect{r.Intn(12000) - 6000, r.Intn(6000) - 3000, r.Intn(5000) - 200, r.Intn(3000) - 200}}
		}
		p := PlanWindow(displays, saved)
		var work *Rect
		for j := range displays {
			if displays[j].ID == p.Display {
				work = &displays[j].Work
			}
		}
		if !p.Positioned || work == nil {
			t.Fatalf("no display chosen for %+v %+v: %+v", displays, saved, p)
		}
		if !p.Bounds.Inside(*work) || p.MinWidth > work.Width || p.MinHeight > work.Height || p.Bounds.Width < p.MinWidth || p.Bounds.Height < p.MinHeight {
			t.Fatalf("displays %+v saved %+v: plan %+v does not fit %+v", displays, saved, p, *work)
		}
		// The same goes for a window that comes to rest anywhere: moved, it lies inside its display.
		if saved != nil && saved.valid() {
			on, _, _ := displayFor(displays, saved)
			if fit := FitWindow(saved.Bounds, on, displays); fit.Move && !fit.Bounds.Inside(on.Work) {
				t.Fatalf("displays %+v window %+v: fitted to %+v, not inside %+v", displays, saved.Bounds, fit, on)
			}
		}
	}
}

func TestAWindowIsMovedOnlyWhenItDoesNotFitItsDisplay(t *testing.T) {
	roomy := oneDisplay(1920, 1032)
	cases := []struct {
		name     string
		displays []Display
		on       int
		bounds   Rect
		want     Rect
		move     bool
	}{
		{"in view", roomy, 0, Rect{100, 60, 1400, 900}, Rect{100, 60, 1400, 900}, false},
		{"snapped to the left half", roomy, 0, Rect{-7, 0, 974, 1039}, Rect{-7, 0, 974, 1039}, false},
		{"snapped to the right half", roomy, 0, Rect{953, 0, 974, 1039}, Rect{953, 0, 974, 1039}, false},
		{"spread over two displays on purpose", []Display{{ID: "a", Work: Rect{0, 0, 1920, 1032}}, {ID: "b", Work: Rect{1920, 0, 1920, 1032}}}, 1, Rect{900, 20, 2800, 1000}, Rect{900, 20, 2800, 1000}, false},
		{"too large for the laptop", laptopAndMonitor, 0, Rect{-100, 30, 1540, 970}, Rect{0, 0, 1280, 672}, true},
		{"the right end of the title bar is off the screen", roomy, 0, Rect{1200, 60, 1000, 700}, Rect{920, 60, 1000, 700}, true},
		{"the title bar is above the screen", roomy, 0, Rect{100, -40, 1000, 700}, Rect{100, 0, 1000, 700}, true},
		{"smaller than the display allows", roomy, 0, Rect{1300, 600, 600, 500}, Rect{1280, 516, 640, 516}, true},
	}
	for _, c := range cases {
		got := FitWindow(c.bounds, c.displays[c.on], c.displays)
		if width, height := minimumOn(c.displays[c.on].Work); got.Bounds != c.want || got.Move != c.move || got.MinWidth != width || got.MinHeight != height {
			t.Errorf("%s: %+v, want %+v (move %v)", c.name, got, c.want, c.move)
		}
	}
	// Before the list of screens is known, the one the window is on is enough to say that it fits.
	if got := FitWindow(Rect{10, 10, 900, 600}, roomy[0], nil); got.Move {
		t.Errorf("moved without need: %+v", got)
	}
	if got := FitWindow(Rect{0, 0, 900, 464}, Display{ID: "tiny", Work: Rect{0, 0, 911, 464}}, nil); got.Move || got.MinWidth != 540 || got.MinHeight != 464 {
		t.Errorf("a display smaller than the minimum lowers it: %+v", got)
	}
}

func TestWhatTheWindowReportsBecomesTheStateToRemember(t *testing.T) {
	normal := WindowState{Version: 1, Bounds: Rect{100, 60, 1400, 900}}
	maximised := WindowState{Version: 1, Bounds: normal.Bounds, Maximised: true}
	cases := []struct {
		name                             string
		prev                             WindowState
		bounds                           Rect
		maximised, minimised, fullscreen bool
		want                             WindowState
	}{
		{"moved", normal, Rect{120, 80, 1300, 800}, false, false, false, WindowState{Version: 1, Bounds: Rect{120, 80, 1300, 800}}},
		{"maximised: the flag is kept, the bounds of the screen are not", normal, Rect{-8, -8, 1936, 1048}, true, false, false, maximised},
		{"minimised from maximised, where Windows parks a window at -32000", maximised, Rect{-32000, -32000, 160, 28}, true, true, false, maximised},
		{"full screen", normal, Rect{0, 0, 1536, 864}, false, false, true, normal},
		{"restored: the flag goes and the bounds count again", maximised, Rect{100, 60, 1400, 900}, false, false, false, normal},
		{"bounds that make no sense keep the last good ones", normal, Rect{}, false, false, false, normal},
		{"maximised, then moved to another display: remembered in the middle of that one", maximised, Rect{1912, -8, 1936, 1048}, true, false, false,
			WindowState{Version: 1, Bounds: Rect{2180, 66, 1400, 900}, Maximised: true}},
	}
	for _, c := range cases {
		if got := NextWindowState(c.prev, c.bounds, c.maximised, c.minimised, c.fullscreen); got != c.want {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}

func TestTheWorkAreaIsInTheUnitOfWindowBounds(t *testing.T) {
	// Values the toolkit's screen code gives for these screens.
	if got := WorkAreaDIP("windows", Rect{1280, -360, 1920, 1032}, Rect{1920, 0, 1920, 1032}, 1); got != (Rect{1280, -360, 1920, 1032}) {
		t.Fatalf("windows: %+v", got)
	}
	// macOS, a 2x panel right of a 1x first screen: the toolkit leaves the work area in pixels there.
	if got := WorkAreaDIP("darwin", Rect{3840, 272, 3024, 1748}, Rect{3840, 272, 3024, 1748}, 2); got != (Rect{1920, 136, 1512, 874}) {
		t.Fatalf("macOS, second screen: %+v", got)
	}
	if got := WorkAreaDIP("darwin", Rect{0, 38, 1512, 874}, Rect{0, 76, 3024, 1748}, 2); got != (Rect{0, 38, 1512, 874}) {
		t.Fatalf("macOS, first screen: %+v", got)
	}
}

func TestWindowJSON(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "window.json")
	if ReadWindowState(dir) != nil {
		t.Fatal("a state was read from an empty folder")
	}
	if err := WriteWindowState(dir, WindowState{Bounds: Rect{100, 60, 1400, 900}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if want := `{"version":1,"bounds":{"x":100,"y":60,"width":1400,"height":900},"maximised":false}` + "\n"; err != nil || string(data) != want {
		t.Fatalf("window.json holds %q %v, want %q", data, err, want)
	}
	want := WindowState{Version: 1, Bounds: Rect{-1800, -100, 1500, 900}, Maximised: true}
	if err := WriteWindowState(dir, want); err != nil {
		t.Fatal(err)
	}
	if got := ReadWindowState(dir); got == nil || *got != want {
		t.Fatalf("read back %+v", got)
	}
	if st, err := os.Stat(file); err != nil || (st.Mode().Perm() != 0o600 && os.PathSeparator == '/') {
		t.Fatalf("file mode: %v %v", st, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("a temporary file was left behind: %v", entries)
	}
	if err := WriteWindowState(dir, WindowState{}); err == nil {
		t.Fatal("an empty state was written")
	}
	for _, junk := range []string{"", "{", "null", `{"version":1}`, `{"version":1,"bounds":{"x":0,"y":0,"width":"wide","height":700}}`, `[1,2,3]`} {
		_ = os.WriteFile(file, []byte(junk), 0o600)
		if got := ReadWindowState(dir); got != nil {
			t.Fatalf("%q was read as %+v", junk, *got)
		}
	}
}
