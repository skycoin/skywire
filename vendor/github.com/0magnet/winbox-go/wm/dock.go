package wm

// Docking pins a window to an edge of the viewport, where it keeps a fixed
// thickness and stretches along that edge. WinBox.js has no docking; it is
// opt-in here, and the zero value of every type below means "not docked".
//
// A dock is maximize with one axis pinned to a thickness. What it adds is
// reservation: a DockReserve dock takes its strip out of the viewport, so a
// maximized window fills what is left and the minimize row lines up above
// it. Per-window Top, Right, Bottom and Left offsets are ignored while
// docked.

// Edge is the side of the viewport a window is docked to. The zero value,
// EdgeNone, means the window is not docked.
type Edge uint8

// The four edges a window can dock to.
const (
	EdgeNone Edge = iota
	EdgeTop
	EdgeRight
	EdgeBottom
	EdgeLeft
)

// String names the edge, as used in the window's CSS class.
func (e Edge) String() string {
	switch e {
	case EdgeTop:
		return "top"
	case EdgeRight:
		return "right"
	case EdgeBottom:
		return "bottom"
	case EdgeLeft:
		return "left"
	case EdgeNone:
	}
	return "none"
}

// Vertical reports whether the edge runs along the top or bottom, so the
// dock's thickness is a height rather than a width.
func (e Edge) Vertical() bool { return e == EdgeTop || e == EdgeBottom }

// DockMode is what a dock does to the space it occupies. The zero value
// reserves it.
type DockMode uint8

// The two ways a dock can relate to the rest of the viewport.
const (
	// DockReserve takes the dock's strip out of the area other windows treat
	// as the viewport.
	DockReserve DockMode = iota
	// DockOverlay leaves the viewport alone, so the dock sits over whatever
	// is behind it.
	DockOverlay
)

type dockGeom struct {
	x, y, w, h float64
	valid      bool
}

// ContentBox is the area left after every reserving dock: where a maximized
// window goes and where the minimize row lines up.
func (m *Manager) ContentBox() Rect {
	x, y, w, h := m.dockContentBox()
	return Rect{x, y, w, h}
}

func (m *Manager) dockContentBox() (x, y, w, h float64) {
	return m.dockBoxBefore(nil)
}

// dockBoxBefore is the area available to the given docked window: the
// viewport less every reserving dock ahead of it. Hidden and minimized docks
// reserve nothing.
func (m *Manager) dockBoxBefore(before *Window) (x, y, w, h float64) {
	x, y, w, h = 0, 0, m.Width, m.Height
	for _, d := range m.docked {
		if d == before {
			return
		}
		if d.dockMode != DockReserve || d.Hidden || d.Min || d.dock == EdgeNone {
			continue
		}
		t := d.dockThickIn(w, h)
		switch d.dock {
		case EdgeTop:
			y += t
			h -= t
		case EdgeBottom:
			h -= t
		case EdgeLeft:
			x += t
			w -= t
		case EdgeRight:
			w -= t
		case EdgeNone:
		}
	}
	return
}

// dockThickIn clamps the thickness to the box and the window's minimum.
func (w *Window) dockThickIn(boxW, boxH float64) float64 {
	t := w.dockThick
	var lo, hi float64
	if w.dock.Vertical() {
		lo, hi = w.MinHeight, boxH
	} else {
		lo, hi = w.MinWidth, boxW
	}
	if t < lo {
		t = lo
	}
	if t > hi {
		t = hi
	}
	if t < 0 {
		t = 0
	}
	return t
}

// clampDockThick keeps a drag past either end from banking travel.
func (w *Window) clampDockThick() {
	_, _, bw, bh := w.m.dockBoxBefore(w)
	w.dockThick = w.dockThickIn(bw, bh)
}

// Dock pins the window to an edge with the given thickness, a height for the
// top or bottom and a width for the left or right. A zero size keeps the
// window's current extent on that axis. Docking cancels maximize and
// fullscreen and restores a minimized window. Undock puts the floating
// geometry back.
func (w *Window) Dock(edge Edge, size Unit) *Window {
	if edge == EdgeNone {
		return w.Undock()
	}
	m := w.m
	if m.fullscreen != nil {
		m.cancelFullscreen()
	}
	if w.Min {
		m.removeMinStack(w)
	}
	if w.Max {
		w.Max = false
		w.setClass("max", false)
	}

	// Remembered once, on the way in, so re-docking to another edge does not
	// overwrite it with the strip.
	if w.dock == EdgeNone {
		w.preDock = dockGeom{w.X, w.Y, w.Width, w.Height, true}
		m.docked = append(m.docked, w)
	} else {
		w.setClass("dock-"+w.dock.String(), false)
	}

	switch {
	case size.Given() && edge.Vertical():
		w.dockThick = size.Resolve(m.Height, 0)
	case size.Given():
		w.dockThick = size.Resolve(m.Width, 0)
	case w.dockThick == 0 && edge.Vertical():
		w.dockThick = w.Height
	case w.dockThick == 0:
		w.dockThick = w.Width
	}

	w.dock = edge
	w.setClass("dock", true)
	w.setClass("dock-"+edge.String(), true)

	m.updateDocks()

	if w.OnDock != nil {
		w.OnDock(w, edge)
	}
	return w
}

// Undock returns the window to floating, at the position and size it had
// when it docked.
func (w *Window) Undock() *Window {
	if w.dock == EdgeNone {
		return w
	}
	m := w.m
	w.setClass("dock-"+w.dock.String(), false)
	w.setClass("dock", false)
	w.dock = EdgeNone
	m.docked = m.remove(m.docked, w)

	if w.preDock.valid {
		w.X, w.Y = w.preDock.x, w.preDock.y
		w.Width, w.Height = w.preDock.w, w.preDock.h
		w.preDock.valid = false
	}
	w.applySize()
	w.applyPos()

	// The docks behind it inherit the space it gave up.
	m.updateDocks()

	if w.OnUndock != nil {
		w.OnUndock(w)
	}
	return w
}

// ToggleDock undocks a docked window, and docks a floating one to the edge
// nearest its center. It is what the dock button does.
func (w *Window) ToggleDock() *Window {
	if w.dock != EdgeNone {
		return w.Undock()
	}
	f := w.frame
	cx, cy := f.X+f.W/2, f.Y+f.H/2
	edge, best := EdgeLeft, cx
	if d := w.m.Width - cx; d < best {
		edge, best = EdgeRight, d
	}
	if cy < best {
		edge, best = EdgeTop, cy
	}
	if d := w.m.Height - cy; d < best {
		edge = EdgeBottom
	}
	return w.Dock(edge, Unit{})
}

// Docked reports which edge the window is docked to, or EdgeNone.
func (w *Window) Docked() Edge { return w.dock }

// DockMode reports how the window's dock treats the space it covers.
func (w *Window) DockMode() DockMode { return w.dockMode }

// SetDockMode sets how the window's dock treats the space it covers.
func (w *Window) SetDockMode(mode DockMode) *Window {
	w.dockMode = mode
	if w.dock != EdgeNone {
		w.m.updateDocks()
	}
	return w
}

// DockThickness is the dock's current extent across its edge, in pixels.
func (w *Window) DockThickness() float64 { return w.dockThick }

// SetDockThickness resizes a docked window across its edge. It does nothing
// to an undocked window.
func (w *Window) SetDockThickness(px float64) *Window {
	if w.dock == EdgeNone {
		return w
	}
	w.dockThick = px
	w.m.updateDocks()
	return w
}

// updateDocks re-places every docked window and re-fits any maximized window
// to the area they leave. An undocked maximized window does not follow the
// viewport in WinBox.js, so it is re-fitted only when docks are in play.
func (m *Manager) updateDocks() {
	for _, d := range m.docked {
		if d.dock == EdgeNone || d.Hidden || d.Min {
			continue
		}
		bx, by, bw, bh := m.dockBoxBefore(d)
		t := d.dockThickIn(bw, bh)
		switch d.dock {
		case EdgeTop:
			d.ResizeRaw(bw, t)
			d.MoveRaw(bx, by)
		case EdgeBottom:
			d.ResizeRaw(bw, t)
			d.MoveRaw(bx, by+bh-t)
		case EdgeLeft:
			d.ResizeRaw(t, bh)
			d.MoveRaw(bx, by)
		case EdgeRight:
			d.ResizeRaw(t, bh)
			d.MoveRaw(bx+bw-t, by)
		case EdgeNone:
		}
	}
	if len(m.docked) > 0 {
		x, y, w, h := m.dockContentBox()
		for _, win := range m.windows {
			if win.Max && win.dock == EdgeNone && !win.Hidden && !win.Min {
				win.ResizeRaw(w-win.Left-win.Right, h-win.Top-win.Bottom)
				win.MoveRaw(x+win.Left, y+win.Top)
			}
		}
	}
	m.updateMinStack()
}

// dockHandleFor is the one resize handle a docked window keeps: the one
// facing the content.
func dockHandleFor(e Edge) Part {
	switch e {
	case EdgeTop:
		return PartS
	case EdgeBottom:
		return PartN
	case EdgeLeft:
		return PartE
	case EdgeRight:
		return PartW
	case EdgeNone:
	}
	return PartNone
}
