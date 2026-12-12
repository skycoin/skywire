package wm

import (
	"math"
	"time"
)

// Rect is an axis-aligned rectangle in viewport pixels.
type Rect struct {
	X, Y, W, H float64
}

// Contains reports whether x, y is inside the rectangle, counting the left
// and top edges and not the right and bottom ones.
func (r Rect) Contains(x, y float64) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Window is one window. Its exported fields are the WinBox.js properties;
// a program may change them and then call Move or Resize with zero Units to
// apply the stored values.
type Window struct {
	ID string

	X, Y                float64
	Width, Height       float64
	MinWidth, MinHeight float64
	// MaxWidth and MaxHeight cap the window, or are zero for no cap, in which
	// case the limit is whatever the viewport allows at the time.
	MaxWidth, MaxHeight float64
	Top, Right          float64
	Bottom, Left        float64
	Header              float64
	Border              float64
	Index               int
	Overflow            bool
	Title               string

	Min     bool
	Max     bool
	Full    bool
	Hidden  bool
	Focused bool
	Modal   bool

	// DockButton shows a dock button in the title bar.
	DockButton bool

	// Surface is the renderer. It may be nil.
	Surface Surface
	// Host is the renderer's own object for the window.
	Host any

	OnClose      func(w *Window, force bool) bool
	OnFocus      func(w *Window)
	OnBlur       func(w *Window)
	OnMove       func(w *Window, x, y float64)
	OnResize     func(w *Window, width, height float64)
	OnFullscreen func(w *Window)
	OnMaximize   func(w *Window)
	OnMinimize   func(w *Window)
	OnRestore    func(w *Window)
	OnHide       func(w *Window)
	OnShow       func(w *Window)
	OnDock       func(w *Window, edge Edge)
	OnUndock     func(w *Window)

	m       *Manager
	seq     int
	closed  bool
	classes map[string]bool
	frame   Rect

	dock      Edge
	dockThick float64
	dockMode  DockMode
	preDock   dockGeom

	grabPart       Part
	grabX, grabY   float64
	lastTitlePress int64
}

// Manager returns the manager the window belongs to.
func (w *Window) Manager() *Manager { return w.m }

// Closed reports whether Close has removed the window.
func (w *Window) Closed() bool { return w.closed }

// Frame is where the window is drawn now, which is not its stored geometry
// while it is minimized, maximized or docked.
func (w *Window) Frame() Rect { return w.frame }

// Body is the content area inside the frame: below the title bar and inside
// the border, which maximized and docked windows do not have.
func (w *Window) Body() Rect {
	f := w.frame
	head := w.Header
	if w.HasClass("no-header") {
		head = 0
	}
	b := w.Border
	if w.Max || w.dock != EdgeNone {
		b = 0
	}
	r := Rect{f.X + b, f.Y + head, f.W - 2*b, f.H - head - b}
	if r.W < 0 {
		r.W = 0
	}
	if r.H < 0 {
		r.H = 0
	}
	return r
}

func (w *Window) surfacePlace(x, y float64) {
	if w.Surface != nil {
		w.Surface.Place(w, x, y)
	}
}

func (w *Window) surfaceSize(width, height float64) {
	if w.Surface != nil {
		w.Surface.Size(w, width, height)
	}
}

func (w *Window) raise(index int) {
	if w.Surface != nil {
		w.Surface.Raise(w, index)
	}
}

func (w *Window) setClass(name string, on bool) {
	if on {
		w.classes[name] = true
	} else {
		delete(w.classes, name)
	}
	if w.Surface != nil {
		w.Surface.Class(w, name, on)
	}
}

// AddClass adds a class. The built-in modifiers are no-min, no-max, no-full,
// no-close, no-resize, no-move, no-header, no-animation and no-shadow.
func (w *Window) AddClass(class string) *Window {
	w.setClass(class, true)
	return w
}

// RemoveClass removes a class.
func (w *Window) RemoveClass(class string) *Window {
	w.setClass(class, false)
	return w
}

// HasClass reports whether the window has the class.
func (w *Window) HasClass(class string) bool {
	if r, ok := w.Surface.(ClassReader); ok {
		return r.HasClass(w, class)
	}
	return w.classes[class]
}

// ToggleClass toggles a class.
func (w *Window) ToggleClass(class string) *Window {
	if w.HasClass(class) {
		return w.RemoveClass(class)
	}
	return w.AddClass(class)
}

// Focus brings the window to the front and marks it focused.
func (w *Window) Focus() *Window {
	if w.Focused {
		return w
	}
	m := w.m
	if len(m.windows) > 1 {
		for i := len(m.windows) - 1; i >= 0; i-- {
			last := m.windows[i]
			if last.Focused {
				last.Blur()
				m.windows = m.remove(m.windows, w)
				m.windows = append(m.windows, w)
				break
			}
		}
	}
	m.index++
	w.raise(m.index)
	w.Index = m.index
	w.setClass("focus", true)
	w.Focused = true
	if w.OnFocus != nil {
		w.OnFocus(w)
	}
	return w
}

// Blur removes focus from the window.
func (w *Window) Blur() *Window {
	if w.Focused {
		w.setClass("focus", false)
		w.Focused = false
		if w.OnBlur != nil {
			w.OnBlur(w)
		}
	}
	return w
}

// Hide makes the window invisible without closing it.
func (w *Window) Hide() *Window {
	if !w.Hidden {
		if w.OnHide != nil {
			w.OnHide(w)
		}
		w.Hidden = true
		w.setClass("hide", true)
		// A dock put away gives its strip back to everyone else.
		if len(w.m.docked) > 0 {
			w.m.updateDocks()
		}
	}
	return w
}

// Show makes a hidden window visible again.
func (w *Window) Show() *Window {
	if w.Hidden {
		if w.OnShow != nil {
			w.OnShow(w)
		}
		w.Hidden = false
		w.setClass("hide", false)
		if len(w.m.docked) > 0 {
			w.m.updateDocks()
		}
	}
	return w
}

// Minimize collapses the window into the row along the bottom.
func (w *Window) Minimize() *Window {
	m := w.m
	if m.fullscreen != nil {
		m.cancelFullscreen()
	}
	if w.Max {
		w.setClass("max", false)
		w.Max = false
	}
	if !w.Min {
		// Min goes up before anything moves the window, so OnMove and OnResize
		// can tell being parked in the row from being arranged.
		m.minimized = append(m.minimized, w)
		w.setClass("min", true)
		w.Min = true
		m.updateMinStack()

		// A minimized dock stops reserving its strip.
		if w.dock != EdgeNone {
			m.updateDocks()
		}
		if w.Focused {
			w.Blur()
			m.focusNext()
		}
		if w.OnMinimize != nil {
			w.OnMinimize(w)
		}
	}
	return w
}

// Restore returns a minimized or maximized window to its normal state.
func (w *Window) Restore() *Window {
	m := w.m
	if m.fullscreen != nil {
		m.cancelFullscreen()
	}
	if w.Min {
		m.removeMinStack(w)
		// A window docked when it was minimized goes back to its edge.
		if w.dock != EdgeNone {
			m.updateDocks()
		} else {
			w.applySize()
			w.applyPos()
		}
		if w.OnRestore != nil {
			w.OnRestore(w)
		}
	}
	if w.Max {
		w.Max = false
		w.setClass("max", false)
		w.applySize()
		w.applyPos()
		if w.OnRestore != nil {
			w.OnRestore(w)
		}
	}
	return w
}

// Maximize fills the area the docks leave, less the Top, Right, Bottom and
// Left offsets.
func (w *Window) Maximize() *Window {
	m := w.m
	if m.fullscreen != nil {
		m.cancelFullscreen()
	}
	if w.Min {
		m.removeMinStack(w)
	}
	if w.dock != EdgeNone {
		w.Undock()
	}
	if !w.Max {
		w.setClass("max", true)
		// Before the raw calls, as in Minimize.
		w.Max = true
		cx, cy, cw, ch := m.dockContentBox()
		w.ResizeRaw(cw-w.Left-w.Right, ch-w.Top-w.Bottom)
		w.MoveRaw(cx+w.Left, cy+w.Top)
		if w.OnMaximize != nil {
			w.OnMaximize(w)
		}
	}
	return w
}

// Fullscreen toggles fullscreen on the window's body. It needs a Surface
// that implements FullscreenSurface.
func (w *Window) Fullscreen() *Window {
	m := w.m
	if w.Min {
		m.removeMinStack(w)
		w.applySize()
		w.applyPos()
	}
	// Fullscreen may have been left by the user directly.
	if m.fullscreen == nil || !m.cancelFullscreen() {
		if fs, ok := w.Surface.(FullscreenSurface); ok {
			fs.FullscreenEnter(w)
		}
		m.fullscreen = w
		w.Full = true
		if w.OnFullscreen != nil {
			w.OnFullscreen(w)
		}
	}
	return w
}

// Close removes the window. When OnClose returns true the close is canceled
// and Close returns true. force tells the callback that closing must not be
// prevented. Closing a closed window does nothing.
func (w *Window) Close(force bool) bool {
	if w.closed {
		return false
	}
	if w.OnClose != nil && w.OnClose(w, force) {
		return true
	}
	m := w.m
	if w.Min {
		m.removeMinStack(w)
	}
	if w.dock != EdgeNone {
		w.dock = EdgeNone
		m.docked = m.remove(m.docked, w)
		defer m.updateDocks()
	}
	m.windows = m.remove(m.windows, w)
	if m.grab == w {
		m.grab = nil
	}
	if m.pressWindow == w {
		m.pressWindow, m.pressPart = nil, PartNone
	}
	w.closed = true
	if w.Surface != nil {
		w.Surface.Remove(w)
	}
	if w.Focused {
		m.focusNext()
	}
	return false
}

// Move sets the window position. Zero-value Units re-apply the stored
// position.
func (w *Window) Move(x, y Unit) *Window {
	var xv, yv float64
	if x.Unset() && y.Unset() {
		xv, yv = w.X, w.Y
	} else {
		if x.Given() {
			xv = x.Resolve(w.m.Width-w.Left-w.Right, w.Width)
		}
		if y.Given() {
			yv = y.Resolve(w.m.Height-w.Top-w.Bottom, w.Height)
		}
		w.X, w.Y = xv, yv
	}
	w.MoveRaw(xv, yv)
	return w
}

// Resize sets the window size. Zero-value Units re-apply the stored size.
func (w *Window) Resize(width, height Unit) *Window {
	var wv, hv float64
	if width.Unset() && height.Unset() {
		wv, hv = w.Width, w.Height
	} else {
		// A percentage is of the room the window has now.
		if width.Given() {
			wv = width.Resolve(w.m.Width-w.Left-w.Right, 0)
		}
		if height.Given() {
			hv = height.Resolve(w.m.Height-w.Top-w.Bottom, 0)
		}
		if w.MaxWidth > 0 {
			wv = math.Min(wv, w.MaxWidth)
		}
		if w.MaxHeight > 0 {
			hv = math.Min(hv, w.MaxHeight)
		}
		w.Width, w.Height = wv, hv
		wv = math.Max(wv, w.MinWidth)
		hv = math.Max(hv, w.MinHeight)
	}
	w.ResizeRaw(wv, hv)
	return w
}

func (w *Window) applyPos()  { w.Move(Unit{}, Unit{}) }
func (w *Window) applySize() { w.Resize(Unit{}, Unit{}) }

// MoveRaw places the frame without touching the stored X and Y, the
// WinBox.js move(x, y, true).
func (w *Window) MoveRaw(x, y float64) {
	w.frame.X, w.frame.Y = x, y
	w.surfacePlace(x, y)
	if w.OnMove != nil {
		w.OnMove(w, x, y)
	}
}

// ResizeRaw sizes the frame without touching the stored Width and Height,
// the WinBox.js resize(w, h, true).
func (w *Window) ResizeRaw(width, height float64) {
	w.frame.W, w.frame.H = width, height
	w.surfaceSize(width, height)
	if w.OnResize != nil {
		w.OnResize(w, width, height)
	}
}

// SetTitle sets the title.
func (w *Window) SetTitle(title string) *Window {
	w.Title = title
	return w
}

// Click runs a title bar button: minimize, maximize, fullscreen, close or
// dock. Other parts do nothing.
func (w *Window) Click(p Part) {
	switch p {
	case PartMin:
		if w.Min {
			w.Restore().Focus()
		} else {
			w.Minimize()
		}
	case PartMax:
		if w.Max {
			w.Restore().Focus()
		} else {
			w.Maximize().Focus()
		}
	case PartFull:
		w.Fullscreen().Focus()
	case PartClose:
		w.Close(false)
	case PartDock:
		w.ToggleDock().Focus()
	default:
	}
}

// Press is a press on the title bar or a resize handle at x, y. It focuses
// the window, restores a minimized one, toggles maximize on a double press
// of the title bar, and otherwise starts a drag. It reports whether a drag
// started, in which case GrabMove and GrabEnd follow.
func (w *Window) Press(p Part, x, y float64, now time.Time) bool {
	w.Focus()
	if p == PartTitle {
		if w.Min {
			w.Restore()
			return false
		}
		if !w.HasClass("no-max") {
			ms := now.UnixMilli()
			diff := ms - w.lastTitlePress
			w.lastTitlePress = ms
			if diff < 300 {
				if w.Max {
					w.Restore()
				} else {
					w.Maximize()
				}
				return false
			}
		}
	}
	if w.Min {
		return false
	}
	w.grabPart = p
	w.grabX, w.grabY = x, y
	return true
}

// GrabEnd ends a drag started by Press.
func (w *Window) GrabEnd() { w.grabPart = PartNone }

// GrabMove carries a drag started by Press to the pointer at x, y, moving or
// resizing the window within the viewport.
func (w *Window) GrabMove(px, py float64) {
	dir := w.grabPart
	if dir == PartNone {
		return
	}
	m := w.m
	offsetX := px - w.grabX
	offsetY := py - w.grabY

	oldW, oldH, oldX, oldY := w.Width, w.Height, w.X, w.Y
	var resizeW, resizeH, moveX, moveY bool

	// A docked window's one live handle sets the thickness, and dragging its
	// title pulls it off the edge.
	if w.dock != EdgeNone {
		if dir != PartTitle {
			if dir != dockHandleFor(w.dock) {
				return
			}
			// From the pointer, not Width and Height, which hold the geometry
			// Undock will restore.
			switch w.dock {
			case EdgeTop:
				w.dockThick += offsetY
			case EdgeBottom:
				w.dockThick -= offsetY
			case EdgeLeft:
				w.dockThick += offsetX
			case EdgeRight:
				w.dockThick -= offsetX
			case EdgeNone:
			}
			w.clampDockThick()
			m.updateDocks()
			w.grabX, w.grabY = px, py
			return
		}
		w.Undock()
	}

	if dir == PartTitle {
		if w.HasClass("no-move") {
			return
		}
		w.X += offsetX
		w.Y += offsetY
		moveX, moveY = true, true
	} else {
		switch dir {
		case PartE, PartSE, PartNE:
			w.Width += offsetX
			resizeW = true
		case PartW, PartSW, PartNW:
			w.X += offsetX
			w.Width -= offsetX
			resizeW, moveX = true, true
		default:
		}
		switch dir {
		case PartS, PartSE, PartSW:
			w.Height += offsetY
			resizeH = true
		case PartN, PartNE, PartNW:
			w.Y += offsetY
			w.Height -= offsetY
			resizeH, moveY = true, true
		default:
		}
	}

	// The limit is what the viewport allows now; a caller's own maximum
	// applies on top of that.
	if resizeW {
		limit := m.Width - w.X - w.Right
		if w.MaxWidth > 0 && w.MaxWidth < limit {
			limit = w.MaxWidth
		}
		w.Width = math.Max(math.Min(w.Width, limit), w.MinWidth)
		resizeW = w.Width != oldW
	}
	if resizeH {
		limit := m.Height - w.Y - w.Bottom
		if w.MaxHeight > 0 && w.MaxHeight < limit {
			limit = w.MaxHeight
		}
		w.Height = math.Max(math.Min(w.Height, limit), w.MinHeight)
		resizeH = w.Height != oldH
	}
	if resizeW || resizeH {
		w.applySize()
	}

	if moveX {
		if w.Max {
			switch {
			case px < m.Width/3:
				w.X = w.Left
			case px > m.Width/3*2:
				w.X = m.Width - w.Width - w.Right
			default:
				w.X = m.Width/2 - w.Width/2
			}
			w.X += offsetX
		}
		high := m.Width - w.Width - w.Right
		low := w.Left
		if w.Overflow {
			high = m.Width - 30
			low = 30 - w.Width
		}
		w.X = math.Max(math.Min(w.X, high), low)
		moveX = w.X != oldX
	}
	if moveY {
		if w.Max {
			w.Y = w.Top + offsetY
		}
		high := m.Height - w.Height - w.Bottom
		if w.Overflow {
			high = m.Height - w.Header
		}
		w.Y = math.Max(math.Min(w.Y, high), w.Top)
		moveY = w.Y != oldY
	}
	if moveX || moveY {
		if w.Max {
			w.Restore()
		}
		w.applyPos()
	}

	if resizeW || moveX {
		w.grabX = px
	}
	if resizeH || moveY {
		w.grabY = py
	}
}
