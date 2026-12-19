// Package wm is the window manager behind winbox-go, with no renderer in it.
//
// It holds the windows, their stacking, geometry and state, and the rules
// WinBox.js applies to them: dragging and resizing with clamping, minimize
// stacking along the bottom, maximize and restore, fullscreen and docking. It
// builds for every GOOS. A renderer draws the windows and feeds it pointer,
// key and viewport events; the DOM one is the winbox package and the Gio one
// is github.com/0magnet/winbox-go/gio.
//
// A renderer is told about every visible change through a Surface. Programs
// are told about the same changes through the On callbacks on each Window,
// which match the WinBox.js callbacks.
package wm

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// Surface is how the manager tells a renderer what changed on a window. All
// methods are called synchronously, before the matching callback runs.
type Surface interface {
	// Place puts the window's frame at x, y.
	Place(w *Window, x, y float64)
	// Size gives the window's frame this width and height.
	Size(w *Window, width, height float64)
	// Class adds or removes a state class (focus, min, max, hide, dock,
	// dock-top and the like, as winbox.css names them).
	Class(w *Window, name string, on bool)
	// Raise sets the window's stacking index.
	Raise(w *Window, index int)
	// Remove takes the closed window off the screen.
	Remove(w *Window)
}

// ClassReader is implemented by a Surface that keeps classes of its own, such
// as a DOM element whose classList a program may change directly. The manager
// then asks it rather than its own record.
type ClassReader interface {
	HasClass(w *Window, name string) bool
}

// FullscreenSurface is implemented by a Surface that can show one window's
// body over everything. Without it the full button does nothing.
type FullscreenSurface interface {
	FullscreenEnter(w *Window)
	FullscreenExit()
	// FullscreenActive reports whether fullscreen is still on. The user may
	// have left it without the manager hearing of it.
	FullscreenActive() bool
}

// Key is an abstract key the manager reacts to.
type Key uint8

// The keys the manager handles itself. Everything else belongs to the
// focused window's content.
const (
	KeyNone Key = iota
	KeyEscape
)

// Manager is a set of windows sharing one viewport.
type Manager struct {
	// Width and Height are the viewport, set by SetViewport.
	Width, Height float64

	windows   []*Window // focus order, last is the most recently focused
	minimized []*Window
	docked    []*Window

	ids        int
	index      int
	seq        int
	fullscreen *Window

	grab        *Window
	pressWindow *Window
	pressPart   Part
}

// NewManager returns a manager for a viewport of the given size.
func NewManager(width, height float64) *Manager {
	return &Manager{Width: width, Height: height, index: 10}
}

// Stack returns all open windows in stacking order (last = topmost).
func (m *Manager) Stack() []*Window { return m.windows }

// Minimized returns the minimized windows in the order they line up.
func (m *Manager) Minimized() []*Window { return m.minimized }

// Docked returns the docked windows in the order they claim space.
func (m *Manager) Docked() []*Window { return m.docked }

// ZOrder returns the open windows from the bottom of the screen to the top:
// by stacking index, then by creation. A renderer draws them in this order.
func (m *Manager) ZOrder() []*Window {
	out := append([]*Window(nil), m.windows...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Index != out[j].Index {
			return out[i].Index < out[j].Index
		}
		return out[i].seq < out[j].seq
	})
	return out
}

// Focused returns the focused window, or nil.
func (m *Manager) Focused() *Window {
	for i := len(m.windows) - 1; i >= 0; i-- {
		if m.windows[i].Focused {
			return m.windows[i]
		}
	}
	return nil
}

// FullscreenWindow returns the window last put in fullscreen while it still
// is, or nil.
func (m *Manager) FullscreenWindow() *Window {
	if m.fullscreen != nil && m.fullscreen.Full && !m.fullscreen.closed {
		return m.fullscreen
	}
	return nil
}

// SetViewport records a new viewport size and re-places what follows it: the
// docks, any maximized window beside them, and the minimize stack.
func (m *Manager) SetViewport(width, height float64) {
	m.Width, m.Height = width, height
	if len(m.docked) > 0 {
		m.updateDocks()
	} else {
		m.updateMinStack()
	}
}

// BlurFocused blurs the focused window. A press outside every window does it.
func (m *Manager) BlurFocused() {
	if w := m.Focused(); w != nil {
		w.Blur()
	}
}

// Options configures a new window. Geometry is in the viewport's pixels.
type Options struct {
	ID    string
	Index int // initial stacking index (0 = auto)
	Title string

	Width     Unit
	Height    Unit
	MinWidth  Unit
	MinHeight Unit
	MaxWidth  Unit
	MaxHeight Unit
	Overflow  bool

	// Autosize sizes the window to ContentWidth by ContentHeight, the
	// measured size of its content, within the limits.
	Autosize      bool
	ContentWidth  float64
	ContentHeight float64

	X Unit
	Y Unit

	Top    Unit
	Left   Unit
	Bottom Unit
	Right  Unit

	Min    bool
	Max    bool
	Hidden bool
	Modal  bool

	Dock     Edge
	DockSize Unit
	DockMode DockMode
	// DockButton shows a dock button in the title bar. The DOM template has
	// none, so it is off unless a renderer asks for it.
	DockButton bool

	Border float64
	Header float64
	Class  []string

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
}

// Open creates a window, focuses it unless it is hidden, and places it. The
// surface may be nil. It follows WinBox.js's constructor step for step.
func (m *Manager) Open(o *Options, s Surface) *Window {
	if o == nil {
		o = &Options{}
	}
	w := &Window{m: m, Surface: s, Host: o.Host, classes: map[string]bool{}}
	m.seq++
	w.seq = m.seq

	x, y := o.X, o.Y
	if !x.Given() && o.Modal {
		x = Center
	}
	if !y.Given() && o.Modal {
		y = Center
	}

	m.ids++
	w.ID = o.ID
	if w.ID == "" {
		w.ID = fmt.Sprintf("winbox-%d", m.ids)
	}
	for _, c := range o.Class {
		w.classes[c] = true
	}
	if o.Modal {
		w.classes["modal"] = true
	}
	w.Modal = o.Modal
	w.DockButton = o.DockButton
	w.Border = o.Border

	w.Header = 35
	if o.Header != 0 {
		w.Header = o.Header
	}
	m.windows = append(m.windows, w)
	w.Title = o.Title

	var top, bottom, left, right float64
	if o.Top.Given() {
		top = o.Top.Resolve(m.Height, 0)
	}
	if o.Bottom.Given() {
		bottom = o.Bottom.Resolve(m.Height, 0)
	}
	if o.Left.Given() {
		left = o.Left.Resolve(m.Width, 0)
	}
	if o.Right.Given() {
		right = o.Right.Resolve(m.Width, 0)
	}

	viewportW := m.Width - left - right
	viewportH := m.Height - top - bottom

	// maxWidth and maxHeight size the window at birth. MaxWidth and MaxHeight
	// cap it afterwards, and only when the caller asked for a cap.
	maxWidth := viewportW
	if o.MaxWidth.Given() {
		maxWidth = o.MaxWidth.Resolve(viewportW, 0)
		w.MaxWidth = maxWidth
	}
	maxHeight := viewportH
	if o.MaxHeight.Given() {
		maxHeight = o.MaxHeight.Resolve(viewportH, 0)
		w.MaxHeight = maxHeight
	}
	minWidth := 150.0
	if o.MinWidth.Given() {
		minWidth = o.MinWidth.Resolve(maxWidth, 0)
	}
	minHeight := w.Header
	if o.MinHeight.Given() {
		minHeight = o.MinHeight.Resolve(maxHeight, 0)
	}

	var width, height float64
	if o.Autosize {
		width = math.Max(math.Min(o.ContentWidth+o.Border*2+1, maxWidth), minWidth)
		height = math.Max(math.Min(o.ContentHeight+w.Header+o.Border+1, maxHeight), minHeight)
	} else {
		width = math.Trunc(math.Max(maxWidth/2, minWidth))
		if o.Width.Given() {
			width = o.Width.Resolve(maxWidth, 0)
		}
		height = math.Trunc(math.Max(maxHeight/2, minHeight))
		if o.Height.Given() {
			height = o.Height.Resolve(maxHeight, 0)
		}
	}

	xv := left
	if x.Given() {
		xv = x.Resolve(viewportW, width)
	}
	yv := top
	if y.Given() {
		yv = y.Resolve(viewportH, height)
	}

	w.X, w.Y = xv, yv
	w.Width, w.Height = width, height
	w.MinWidth, w.MinHeight = minWidth, minHeight
	w.Top, w.Right, w.Bottom, w.Left = top, right, bottom, left
	w.Overflow = o.Overflow

	w.OnClose = o.OnClose
	w.OnFocus = o.OnFocus
	w.OnBlur = o.OnBlur
	w.OnMove = o.OnMove
	w.OnResize = o.OnResize
	w.OnFullscreen = o.OnFullscreen
	w.OnMaximize = o.OnMaximize
	w.OnMinimize = o.OnMinimize
	w.OnRestore = o.OnRestore
	w.OnHide = o.OnHide
	w.OnShow = o.OnShow
	w.OnDock = o.OnDock
	w.OnUndock = o.OnUndock

	if o.Hidden {
		w.Hide()
	} else {
		w.Focus()
	}

	if o.Index != 0 {
		w.Index = o.Index
		w.raise(o.Index)
		if o.Index > m.index {
			m.index = o.Index
		}
	}

	w.dockMode = o.DockMode

	switch {
	case o.Dock != EdgeNone:
		// Placed before docking so the geometry Undock restores is the one the
		// options described, not the strip's.
		w.applySize()
		w.applyPos()
		w.Dock(o.Dock, o.DockSize)
	case o.Max:
		w.Maximize()
	case o.Min:
		w.Minimize()
	default:
		w.applySize()
		w.applyPos()
	}
	return w
}

func (m *Manager) remove(list []*Window, w *Window) []*Window {
	for i, s := range list {
		if s == w {
			return append(list[:i], list[i+1:]...)
		}
	}
	return list
}

func (m *Manager) removeMinStack(w *Window) {
	m.minimized = m.remove(m.minimized, w)
	m.updateMinStack()
	w.setClass("min", false)
	w.Min = false
}

type minStackKey struct{ left, top float64 }

func (m *Manager) updateMinStack() {
	index := map[minStackKey]float64{}
	length := map[minStackKey]float64{}
	for _, w := range m.minimized {
		length[minStackKey{w.Left, w.Top}]++
	}

	// Along the bottom of the area the docks leave, so minimized windows
	// stack above a bottom dock instead of underneath it.
	cx, cy, cw, ch := m.dockContentBox()

	for _, w := range m.minimized {
		key := minStackKey{w.Left, w.Top}
		width := math.Min((cw-w.Left-w.Right)/length[key], 250)
		w.ResizeRaw(math.Trunc(width+1), w.Header)
		w.MoveRaw(math.Trunc(cx+w.Left+index[key]*width), cy+ch-w.Bottom-w.Header)
		index[key]++
	}
}

func (m *Manager) focusNext() {
	for i := len(m.windows) - 1; i >= 0; i-- {
		if w := m.windows[i]; !w.Min {
			w.Focus()
			break
		}
	}
}

func (m *Manager) cancelFullscreen() bool {
	f := m.fullscreen
	f.Full = false
	fs, ok := f.Surface.(FullscreenSurface)
	if ok && fs.FullscreenActive() {
		fs.FullscreenExit()
		return true
	}
	return false
}

// KeyPress handles a key the manager owns and reports whether it did.
// Escape leaves fullscreen.
func (m *Manager) KeyPress(k Key) bool {
	if k == KeyEscape && m.FullscreenWindow() != nil {
		return m.cancelFullscreen()
	}
	return false
}

// PointerDown handles a press at x, y and returns the window and part it
// landed on. A press on a title bar or a resize handle starts a drag that
// PointerMove carries on; a press on a button is a click if the release lands
// on the same button; a press on a body focuses its window; a press on no
// window blurs the focused one.
func (m *Manager) PointerDown(x, y float64, now time.Time) (*Window, Part) {
	m.grab, m.pressWindow, m.pressPart = nil, nil, PartNone
	w, p := m.HitTest(x, y)
	if w == nil {
		m.BlurFocused()
		return nil, PartNone
	}
	switch {
	case p.Button():
		m.pressWindow, m.pressPart = w, p
	case p == PartBody:
		w.Focus()
	case p == PartTitle || p.Handle():
		if w.Press(p, x, y, now) {
			m.grab = w
		}
	}
	return w, p
}

// PointerMove carries on a drag started by PointerDown. It reports whether
// there was one.
func (m *Manager) PointerMove(x, y float64) bool {
	if m.grab == nil {
		return false
	}
	m.grab.GrabMove(x, y)
	return true
}

// PointerUp ends a drag, or clicks the button pressed at PointerDown if the
// release is on it too.
func (m *Manager) PointerUp(x, y float64) {
	if g := m.grab; g != nil {
		m.grab = nil
		g.GrabEnd()
		return
	}
	pw, pp := m.pressWindow, m.pressPart
	m.pressWindow, m.pressPart = nil, PartNone
	if pw == nil {
		return
	}
	if w, p := m.HitTest(x, y); w == pw && p == pp {
		w.Click(p)
	}
}

// Grabbing returns the window being dragged or resized, or nil.
func (m *Manager) Grabbing() *Window { return m.grab }
