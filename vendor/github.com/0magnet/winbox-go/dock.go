//go:build js && wasm

package winbox

import "github.com/0magnet/winbox-go/wm"

// Docking pins a window to an edge of the viewport, where it keeps a fixed
// thickness and stretches along that edge. WinBox.js has no docking; it is
// opt-in, and the zero value of every type here means "not docked". The
// rules live in package wm.

// Edge is the side of the viewport a window is docked to. The zero value,
// EdgeNone, means the window is not docked.
type Edge = wm.Edge

// The four edges a window can dock to.
const (
	EdgeNone   = wm.EdgeNone
	EdgeTop    = wm.EdgeTop
	EdgeRight  = wm.EdgeRight
	EdgeBottom = wm.EdgeBottom
	EdgeLeft   = wm.EdgeLeft
)

// DockMode is what a dock does to the space it occupies. The zero value
// reserves it.
type DockMode = wm.DockMode

// The two ways a dock can relate to the rest of the viewport.
const (
	// DockReserve takes the dock's strip out of the area other windows treat
	// as the viewport: maximize fills what is left, and the minimize stack
	// lines up inside it.
	DockReserve = wm.DockReserve
	// DockOverlay leaves the viewport alone, so the dock sits over whatever is
	// behind it.
	DockOverlay = wm.DockOverlay
)

// Dock pins the window to an edge with the given thickness, a height when
// docking to the top or bottom and a width when docking to the left or right.
// A zero-value size keeps the window's current extent along that axis.
//
// Docking cancels maximize and fullscreen, and restores a minimized window.
// The pre-dock geometry is remembered, and Undock puts it back.
func (w *WinBox) Dock(edge Edge, size Unit) *WinBox {
	w.run(func(c *wm.Window) { c.Dock(edge, size) })
	return w
}

// Undock returns the window to floating, at the position and size it had when
// it docked.
func (w *WinBox) Undock() *WinBox {
	w.run(func(c *wm.Window) { c.Undock() })
	return w
}

// Docked reports which edge the window is docked to, or EdgeNone.
func (w *WinBox) Docked() Edge {
	if w.win == nil {
		return EdgeNone
	}
	return w.win.Docked()
}

// DockThickness is the dock's current extent across its edge, in pixels.
func (w *WinBox) DockThickness() float64 {
	if w.win == nil {
		return 0
	}
	return w.win.DockThickness()
}

// SetDockThickness resizes a docked window across its edge. It is what the
// dock's own resize handle drives, and does nothing to an undocked window.
func (w *WinBox) SetDockThickness(px float64) *WinBox {
	w.run(func(c *wm.Window) { c.SetDockThickness(px) })
	return w
}
