//go:build desktop && windows

package app

import "github.com/wailsapp/wails/v3/pkg/w32"

// mouseHeld reports whether a mouse button is down, as it is while a window is dragged. Both, for a
// mouse whose buttons are swapped.
func mouseHeld() bool {
	const down = 0x8000
	return (w32.GetAsyncKeyState(w32.VK_LBUTTON)|w32.GetAsyncKeyState(w32.VK_RBUTTON))&down != 0
}
