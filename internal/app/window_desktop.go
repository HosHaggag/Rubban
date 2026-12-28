//go:build desktop

package app

import (
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// desktopWindow is the toolkit's window as the keeper needs it. Every call moves itself to the main
// thread and does nothing once the window is destroyed.
type desktopWindow struct {
	app *application.App
	win *application.WebviewWindow
}

func (d desktopWindow) look() (look windowLook, ok bool) {
	application.InvokeSync(func() {
		screen, err := d.win.GetScreen()
		if err != nil || screen == nil {
			return
		}
		look = windowLook{Bounds: Rect(d.win.Bounds()), Maximised: d.win.IsMaximised(), Minimised: d.win.IsMinimised(), Fullscreen: d.win.IsFullscreen(),
			Display: displayOf(screen), Displays: displaysOf(d.app)}
		ok = true
	})
	return look, ok
}

func (d desktopWindow) setMinSize(width, height int) { d.win.SetMinSize(width, height) }

// setBounds sets the size first: on macOS a window grows and shrinks from its lower left corner.
func (d desktopWindow) setBounds(b Rect) {
	d.win.SetSize(b.Width, b.Height)
	d.win.SetPosition(b.X, b.Y)
}

// showMaximised shows the window before it maximises it. The first plain "show" of a process on
// Windows is answered with the state the shortcut asked for, usually a normal window, so the
// toolkit's own one, when the page has loaded, would undo the maximising.
func (d desktopWindow) showMaximised() {
	d.win.Show()
	d.win.Maximise()
}

func (d desktopWindow) held() bool { return mouseHeld() }

func displayOf(s *application.Screen) Display {
	scale := float64(s.ScaleFactor)
	return Display{ID: s.ID, Work: WorkAreaDIP(runtime.GOOS, Rect(s.WorkArea), Rect(s.PhysicalWorkArea), scale), Scale: scale, Primary: s.IsPrimary}
}

func displaysOf(app *application.App) []Display {
	var out []Display
	for _, screen := range app.Screen.GetAll() {
		out = append(out, displayOf(screen))
	}
	return out
}

// displaysAtStart lists the screens for the new window. On macOS another listener of the same event
// fills the toolkit's list, so it can take a moment to be there.
func (s *shell) displaysAtStart() []Display {
	for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		if displays := displaysOf(s.app); len(displays) > 0 || runtime.GOOS != "darwin" || time.Now().After(deadline) {
			return displays
		}
	}
}

// openWindow makes the window and hands it to its keeper. It runs once the app has started: before
// that the toolkit does not know the screens.
func (s *shell) openWindow() {
	saved := ReadWindowState(s.dataDir)
	plan := PlanWindow(s.displaysAtStart(), saved)
	win := s.newWindow(plan)
	save := s.rememberWindow
	if s.smoke {
		save = nil // the smoke test reads window.json and leaves it as it is
	}
	keeper := newWindowKeeper(desktopWindow{s.app, win}, plan, save)
	s.keeper.Store(keeper)
	s.window.Store(win)
	keeper.start(plan, saved, runtime.GOOS, s.smoke)
	for _, event := range []events.WindowEventType{
		events.Common.WindowDidMove, events.Common.WindowDidResize, events.Common.WindowDPIChanged,
		events.Common.WindowMaximise, events.Common.WindowUnMaximise, events.Common.WindowRestore,
		events.Common.WindowUnMinimise, events.Common.WindowUnFullscreen,
	} {
		win.OnWindowEvent(event, func(*application.WindowEvent) { keeper.changed() })
	}
	// A hook runs before the toolkit's own listener takes the window away.
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) { keeper.closing() })
}

func (s *shell) newWindow(plan WindowPlan) *application.WebviewWindow {
	theme := s.storedTheme()
	winTheme, macAppearance := application.SystemDefault, application.DefaultAppearance
	switch theme {
	case "dark":
		winTheme, macAppearance = application.Dark, application.NSAppearanceNameDarkAqua
	case "light":
		winTheme, macAppearance = application.Light, application.NSAppearanceNameAqua
	}
	deny := application.PermissionDeny
	options := application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Rubban · رُبّان",
		Width:            plan.Bounds.Width,
		Height:           plan.Bounds.Height,
		MinWidth:         plan.MinWidth,
		MinHeight:        plan.MinHeight,
		URL:              s.conn.URL,
		Hidden:           s.smoke,
		BackgroundColour: s.backgroundFor(theme),
		DevToolsEnabled:  true,
		// Nothing the page asks for is granted: no camera, microphone or similar.
		Permissions: map[application.PermissionType]application.Permission{
			application.PermissionCamera:     deny,
			application.PermissionMicrophone: deny,
		},
		Windows: application.WindowsWindow{Theme: winTheme},
		Mac:     application.MacWindow{Appearance: macAppearance},
	}
	if plan.Positioned {
		options.X, options.Y, options.InitialPosition = plan.Bounds.X, plan.Bounds.Y, application.WindowXY
	}
	return s.app.Window.NewWithOptions(options)
}

// rememberWindow writes window.json. A folder that cannot be written is said once, not at every move.
func (s *shell) rememberWindow(state WindowState) error {
	err := WriteWindowState(s.dataDir, state)
	if err != nil {
		s.windowWarning.Do(func() { s.logger.Warn("Could not remember the size and place of the window: "+err.Error(), nil) })
	}
	return err
}

// measureWindow is the window for the smoke report. The answer comes from the main thread: one that
// hangs must not hold the report back.
func (s *shell) measureWindow() (window, screen map[string]any, problem string) {
	type answer struct {
		window, screen map[string]any
		problem        string
	}
	answers := make(chan answer, 1)
	go func() {
		for s.keeper.Load() == nil {
			time.Sleep(20 * time.Millisecond)
		}
		window, screen, problem := s.keeper.Load().report()
		answers <- answer{window, screen, problem}
	}()
	select {
	case a := <-answers:
		return a.window, a.screen, a.problem
	case <-time.After(5 * time.Second):
		return nil, nil, "the window did not say where it is within 5 seconds"
	}
}

func (s *shell) focus() {
	win := s.window.Load()
	if win == nil {
		return // still starting: the window is about to come up by itself
	}
	if win.IsMinimised() {
		win.Restore()
	}
	win.Show()
	win.Focus()
}
