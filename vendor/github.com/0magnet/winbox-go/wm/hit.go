package wm

// Part is a piece of a window that a pointer can land on.
type Part uint8

// The parts of a window, as winbox.css lays them out.
const (
	PartNone Part = iota
	// PartFrame is the window but none of its controls: the border around
	// the body, or the title bar of a modal window.
	PartFrame
	// PartBackdrop is the dimmed page behind a modal window.
	PartBackdrop
	PartBody
	PartTitle
	PartN
	PartS
	PartW
	PartE
	PartNW
	PartNE
	PartSE
	PartSW
	PartDock
	PartMin
	PartMax
	PartFull
	PartClose
)

var partNames = [...]string{"none", "frame", "backdrop", "body", "drag", "n", "s", "w", "e", "nw", "ne", "se", "sw", "dock", "min", "max", "full", "close"}

// String names the part as winbox.css does, without the wb- prefix.
func (p Part) String() string {
	if int(p) < len(partNames) {
		return partNames[p]
	}
	return "unknown"
}

// Handle reports whether the part is one of the eight resize handles.
func (p Part) Handle() bool { return p >= PartN && p <= PartSW }

// Button reports whether the part is a title bar button.
func (p Part) Button() bool { return p >= PartDock && p <= PartClose }

// The resize handles' reach, from winbox.css: the top ones overlap the
// title bar, the others sit outside the window so they never cover content.
const (
	handleThick  = 10.0
	handleTopIn  = 5.0
	cornerSize   = 15.0
	ControlWidth = 30.0
)

// handleRects lists the handles topmost first, as later siblings in the DOM
// template sit above earlier ones.
func (w *Window) handleRects() [8]struct {
	p Part
	r Rect
} {
	f := w.frame
	l, t, r, b := f.X, f.Y, f.X+f.W, f.Y+f.H
	return [8]struct {
		p Part
		r Rect
	}{
		{PartSW, Rect{l - handleThick, b, handleThick, handleThick}},
		{PartSE, Rect{r, b, handleThick, handleThick}},
		{PartNE, Rect{r - handleThick, t - handleTopIn, cornerSize, cornerSize}},
		{PartNW, Rect{l - handleTopIn, t - handleTopIn, cornerSize, cornerSize}},
		{PartE, Rect{r, t, handleThick, f.H}},
		{PartW, Rect{l - handleThick, t, handleThick, f.H}},
		{PartS, Rect{l, b, f.W, handleThick}},
		{PartN, Rect{l, t - handleTopIn, f.W, 2 * handleTopIn}},
	}
}

// HandleLive reports whether a resize handle takes the pointer: none on a
// minimized, maximized, modal or no-resize window, and on a docked one only
// the handle facing the content.
func (w *Window) HandleLive(p Part) bool {
	if w.HasClass("no-resize") {
		return false
	}
	if w.dock != EdgeNone {
		return p == dockHandleFor(w.dock)
	}
	return !w.Min && !w.Max && !w.Modal
}

// Controls lists the title bar buttons shown, left to right. They sit at the
// right end of the title bar, ControlWidth each.
func (w *Window) Controls() []Part {
	out := make([]Part, 0, 5)
	if w.DockButton && !w.Modal && !w.Min && !w.HasClass("no-dock") {
		out = append(out, PartDock)
	}
	if !w.HasClass("no-min") && !w.Min && !w.Modal {
		out = append(out, PartMin)
	}
	if !w.HasClass("no-max") && !w.Modal {
		out = append(out, PartMax)
	}
	if !w.HasClass("no-full") && !w.Min && !w.Modal {
		out = append(out, PartFull)
	}
	if !w.HasClass("no-close") {
		out = append(out, PartClose)
	}
	return out
}

// ControlRect is where a title bar button is drawn, or an empty Rect when it
// is not shown.
func (w *Window) ControlRect(p Part) Rect {
	if w.HasClass("no-header") {
		return Rect{}
	}
	cs := w.Controls()
	f := w.frame
	for i, c := range cs {
		if c == p {
			x := f.X + f.W - float64(len(cs)-i)*ControlWidth
			return Rect{x, f.Y, ControlWidth, w.Header}
		}
	}
	return Rect{}
}

// Hit returns the part of the window under x, y, or PartNone.
func (w *Window) Hit(x, y float64) Part {
	if w.Hidden || w.closed {
		return PartNone
	}
	for _, h := range w.handleRects() {
		if h.r.Contains(x, y) && w.HandleLive(h.p) {
			return h.p
		}
	}
	f := w.frame
	if !f.Contains(x, y) {
		return PartNone
	}
	if !w.HasClass("no-header") && y < f.Y+w.Header {
		for _, c := range w.Controls() {
			if w.ControlRect(c).Contains(x, y) {
				return c
			}
		}
		if w.Modal {
			return PartFrame
		}
		return PartTitle
	}
	if w.Body().Contains(x, y) {
		return PartBody
	}
	return PartFrame
}

// HitTest returns the topmost window under x, y and the part of it there. A
// visible modal window takes every press that misses the windows above it.
func (m *Manager) HitTest(x, y float64) (*Window, Part) {
	if fw := m.FullscreenWindow(); fw != nil {
		return fw, PartBody
	}
	z := m.ZOrder()
	for i := len(z) - 1; i >= 0; i-- {
		w := z[i]
		if p := w.Hit(x, y); p != PartNone {
			return w, p
		}
		if w.Modal && !w.Hidden {
			return w, PartBackdrop
		}
	}
	return nil, PartNone
}
