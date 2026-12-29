package app

// Where the window opens and what is remembered of it. This file is plain arithmetic and one small
// file on disk, so it can be tested everywhere; window_keeper.go decides when, and the shell
// (window_desktop.go) asks the toolkit and does what these functions say.
//
// Every size is in device-independent pixels, the unit of the toolkit's window options, of a
// window's bounds and of a screen's work area: a 1920x1080 screen at 150 % is 1280x720 of them.

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"

	"github.com/HosHaggag/rubban/internal/procutil"
)

const (
	defaultWidth, defaultHeight = 1540, 970 // the size the interface was drawn for
	minWidth, minHeight         = 800, 560  // the smallest window where the display has room for others beside it
	leastWidth, leastHeight     = 540, 480  // the smallest one the page is of use in

	// Windows draws a window up to 8 pixels narrower than it says it is: the rest of its frame is an
	// invisible strip for the mouse on the left, the right and the bottom. A window snapped to half
	// the screen therefore reports bounds that reach outside it.
	invisibleFrame = 8

	windowStateVersion = 1
	windowStateFile    = "window.json"
)

// Rect is a window or a work area.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (r Rect) right() int  { return r.X + r.Width }
func (r Rect) bottom() int { return r.Y + r.Height }

// Inside reports whether r lies completely inside outer.
func (r Rect) Inside(outer Rect) bool {
	return r.X >= outer.X && r.Y >= outer.Y && r.right() <= outer.right() && r.bottom() <= outer.bottom()
}

// overlap is the size of the part a and b share, 0 by 0 when they share none.
func overlap(a, b Rect) (width, height int) {
	width = min(a.right(), b.right()) - max(a.X, b.X)
	height = min(a.bottom(), b.bottom()) - max(a.Y, b.Y)
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	return width, height
}

func overlapArea(a, b Rect) int {
	width, height := overlap(a, b)
	return width * height
}

// centredIn is a rectangle of this size, cut to outer where it is larger, in the middle of it.
func centredIn(outer Rect, width, height int) Rect {
	width, height = min(width, outer.Width), min(height, outer.Height)
	return Rect{X: outer.X + (outer.Width-width)/2, Y: outer.Y + (outer.Height-height)/2, Width: width, Height: height}
}

func clamp(v, low, high int) int { return max(low, min(v, high)) }

// Display is one screen: Work is what the taskbar, the menu bar and the Dock leave of it.
type Display struct {
	ID      string
	Work    Rect
	Scale   float64
	Primary bool
}

// usable is false for a screen the system knows nothing about yet.
func (d Display) usable() bool { return d.Work.Width >= 200 && d.Work.Height >= 150 }

// same reports whether nothing a window has to fit changed: the same screen, the same work area and
// scale. A laptop whose scale goes from 100 % to 150 % has a smaller screen as far as windows go.
func (d Display) same(other Display) bool {
	return d.ID == other.ID && d.Work == other.Work && d.Scale == other.Scale
}

// WindowState is what window.json holds: the bounds of the window while it is neither maximised,
// minimised nor full screen, and whether it was maximised when last seen.
type WindowState struct {
	Version   int  `json:"version"`
	Bounds    Rect `json:"bounds"`
	Maximised bool `json:"maximised"`
}

func (s *WindowState) valid() bool {
	if s == nil || s.Version != windowStateVersion {
		return false
	}
	const far = 100000
	b := s.Bounds
	return b.Width >= 200 && b.Width <= 20000 && b.Height >= 150 && b.Height <= 20000 && b.X > -far && b.X < far && b.Y > -far && b.Y < far
}

// WindowPlan says how to open the window.
type WindowPlan struct {
	Bounds     Rect // inside the work area of Display whenever Positioned is set
	Maximised  bool // maximise once the window exists; Bounds is then what it restores to
	MinWidth   int
	MinHeight  int
	Display    string // ID of the display the window opens on
	Positioned bool   // false when no display is known yet: the system places the window
	Restored   bool   // the remembered position was used
}

// minimumOn is the smallest size the window may be given on a display: never more than its work area,
// or it could not be made to fit there at all, and no more than Windows gives a window it snaps to a
// half, a third or a quarter of the screen, as far as the page is of use in that. A window that may
// not get as narrow as its place keeps its left edge there and hangs over the right one: 800 pixels
// on the right half of a 1280 wide screen leave its minimize, maximize and close buttons outside.
func minimumOn(work Rect) (width, height int) {
	return min(minWidth, work.Width, max(leastWidth, work.Width/3)), min(minHeight, work.Height, max(leastHeight, work.Height/2))
}

// displayFor is the display the remembered bounds are on (the one they overlap most, by enough to
// have been on it), else the primary one, else the first.
func displayFor(displays []Display, saved *WindowState) (display Display, onIt, found bool) {
	var usable []Display
	for _, d := range displays {
		if d.usable() {
			usable = append(usable, d)
		}
	}
	if len(usable) == 0 {
		return Display{}, false, false
	}
	if saved != nil {
		best, bestArea := -1, 0
		for i, d := range usable {
			if width, height := overlap(saved.Bounds, d.Work); width >= 120 && height >= 60 && width*height > bestArea {
				best, bestArea = i, width*height
			}
		}
		if best >= 0 {
			return usable[best], true, true
		}
	}
	for _, d := range usable {
		if d.Primary {
			return d, false, true
		}
	}
	return usable[0], false, true
}

// PlanWindow works out where the window opens: on the display it was last on when that is still
// there, never larger than the work area and never with a part of it off the screen, so the title
// bar and its buttons are always in sight. On a first start where the default size does not fit it
// opens maximised.
func PlanWindow(displays []Display, saved *WindowState) WindowPlan {
	if !saved.valid() {
		saved = nil
	}
	plan := WindowPlan{Bounds: Rect{Width: defaultWidth, Height: defaultHeight}, MinWidth: minWidth, MinHeight: minHeight}
	if saved != nil {
		plan.Bounds.Width, plan.Bounds.Height, plan.Maximised = saved.Bounds.Width, saved.Bounds.Height, saved.Maximised
	}
	display, onIt, found := displayFor(displays, saved)
	if !found {
		plan.Bounds.Width, plan.Bounds.Height = max(plan.Bounds.Width, minWidth), max(plan.Bounds.Height, minHeight)
		return plan
	}
	work := display.Work
	plan.Display, plan.Positioned, plan.Restored = display.ID, true, onIt
	plan.MinWidth, plan.MinHeight = minimumOn(work)
	if saved == nil && (defaultWidth > work.Width || defaultHeight > work.Height) {
		// Fill the screen, and keep a smaller frame for when the window is restored.
		plan.Maximised = true
		plan.Bounds.Width, plan.Bounds.Height = work.Width-work.Width/10, work.Height-work.Height/10
	}
	width := clamp(plan.Bounds.Width, plan.MinWidth, work.Width)
	height := clamp(plan.Bounds.Height, plan.MinHeight, work.Height)
	plan.Bounds = centredIn(work, width, height)
	if onIt {
		plan.Bounds = moveInside(Rect{X: saved.Bounds.X, Y: saved.Bounds.Y, Width: width, Height: height}, work)
	}
	return plan
}

// moveInside moves r by as little as possible so that it lies inside work, cutting it down to work
// first where it is larger.
func moveInside(r, work Rect) Rect {
	r.Width, r.Height = min(r.Width, work.Width), min(r.Height, work.Height)
	r.X = clamp(r.X, work.X, work.right()-r.Width)
	r.Y = clamp(r.Y, work.Y, work.bottom()-r.Height)
	return r
}

// WindowFit is what a window needs on the display it has come to.
type WindowFit struct {
	MinWidth, MinHeight int
	Bounds              Rect
	Move                bool // false: it fits as it is, and Bounds is where it is
}

// FitWindow works out what a window needs that has come to rest on a display: the smallest size it
// may have there and, only when a part of it is off the screens or it is smaller than that, new
// bounds inside the display's work area. A window snapped to an edge fits, and so does one spread over
// two displays on purpose.
func FitWindow(bounds Rect, on Display, displays []Display) WindowFit {
	fit := WindowFit{Bounds: bounds}
	fit.MinWidth, fit.MinHeight = minimumOn(on.Work)
	drawn := Rect{X: bounds.X + invisibleFrame, Y: bounds.Y, Width: bounds.Width - 2*invisibleFrame, Height: bounds.Height - invisibleFrame}
	if bounds.Width >= fit.MinWidth && bounds.Height >= fit.MinHeight && (drawn.Inside(on.Work) || onScreens(drawn, displays)) {
		return fit
	}
	grown := Rect{X: bounds.X, Y: bounds.Y, Width: max(bounds.Width, fit.MinWidth), Height: max(bounds.Height, fit.MinHeight)}
	fit.Bounds, fit.Move = moveInside(grown, on.Work), true
	return fit
}

// onScreens reports whether every part of r is on one or another of the displays, which never overlap.
func onScreens(r Rect, displays []Display) bool {
	shown := 0
	for _, d := range displays {
		shown += overlapArea(r, d.Work)
	}
	return shown == r.Width*r.Height
}

// NextWindowState folds what the window reports into the state to remember. Its bounds count only while
// it is in its normal state: a minimised window reports a parking position, a maximised or
// full-screen one the size of the screen.
func NextWindowState(prev WindowState, bounds Rect, maximised, minimised, fullscreen bool) WindowState {
	prev.Version = windowStateVersion
	if minimised || fullscreen {
		return prev
	}
	if maximised {
		prev.Maximised = true
		// Moved to another display while maximised (Win+Shift+arrow): its normal bounds were never on
		// that one, so remember them in the middle of it and the window opens there again.
		if 2*overlapArea(prev.Bounds, bounds) < prev.Bounds.Width*prev.Bounds.Height {
			if there := (WindowState{Version: windowStateVersion, Bounds: centredIn(bounds, prev.Bounds.Width, prev.Bounds.Height), Maximised: true}); there.valid() {
				return there
			}
		}
		return prev
	}
	next := WindowState{Version: windowStateVersion, Bounds: bounds}
	if !next.valid() {
		prev.Maximised = false
		return prev
	}
	return next
}

// WorkAreaDIP returns a screen's work area in the unit window bounds use. The toolkit gives it as it
// is on Windows; on macOS only its physical work area divided by the scale is right for every screen
// (points, counted down from the top of the first screen).
func WorkAreaDIP(goos string, workArea, physicalWorkArea Rect, scale float64) Rect {
	if goos != "darwin" || scale <= 0 {
		return workArea
	}
	points := func(v int) int { return int(math.Round(float64(v) / scale)) }
	return Rect{X: points(physicalWorkArea.X), Y: points(physicalWorkArea.Y), Width: points(physicalWorkArea.Width), Height: points(physicalWorkArea.Height)}
}

// ReadWindowState returns what window.json holds, or nil when there is none or it cannot be used.
func ReadWindowState(dataDir string) *WindowState {
	data, err := os.ReadFile(filepath.Join(dataDir, windowStateFile))
	if err != nil || len(data) > 4096 {
		return nil
	}
	var s WindowState
	if json.Unmarshal(data, &s) != nil || !s.valid() {
		return nil
	}
	return &s
}

// WriteWindowState remembers the window for the next start.
func WriteWindowState(dataDir string, s WindowState) error {
	s.Version = windowStateVersion
	if !s.valid() {
		return errors.New("the window's bounds make no sense")
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return procutil.WriteFileAtomic(filepath.Join(dataDir, windowStateFile), append(data, '\n'), 0o600, 6)
}
