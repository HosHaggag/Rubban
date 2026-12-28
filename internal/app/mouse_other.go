//go:build desktop && !windows

package app

// mouseHeld is only known on Windows. Elsewhere a window that was moved in the middle of a drag is
// moved again when the drag has ended.
func mouseHeld() bool { return false }
