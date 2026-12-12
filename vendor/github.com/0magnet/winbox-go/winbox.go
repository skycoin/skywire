//go:build js && wasm

// Package winbox is a Go/WebAssembly port of WinBox.js
// (https://github.com/nextapps-de/winbox), a modern HTML5 window manager
// for the web. It manipulates the DOM through syscall/js and compiles with
// both the standard Go toolchain (GOOS=js GOARCH=wasm) and TinyGo
// (-target wasm). The stylesheet ships embedded (icons inlined) and is
// injected automatically when the first window is created.
//
// The window rules (stacking, dragging, resizing, minimize, maximize and
// docking) live in package wm, which has no renderer in it. This package is
// its DOM renderer; github.com/0magnet/winbox-go/gio is its Gio renderer.
package winbox

import (
	"fmt"
	"strings"
	"syscall/js"

	"github.com/0magnet/winbox-go/wm"
)

// Control describes a custom titlebar button for AddControl.
type Control struct {
	Class string
	Image string
	Index int
	Click func(event js.Value, w *WinBox)
}

// Options configures a new window. All fields are optional.
type Options struct {
	ID       string
	Index    int // initial z-index (0 = auto)
	Root     js.Value
	Template js.Value
	Title    string
	Icon     string
	Mount    js.Value
	HTML     string
	URL      string

	Width     Unit
	Height    Unit
	MinWidth  Unit
	MinHeight Unit
	MaxWidth  Unit
	MaxHeight Unit
	Autosize  bool
	Overflow  bool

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

	// Dock pins the window to an edge of the viewport. The zero value,
	// EdgeNone, leaves it floating — docking is opt-in and changes nothing for
	// callers that do not ask for it. DockSize is the thickness across that
	// edge, defaulting to whatever the window's extent along that axis would
	// have been. See dock.go.
	Dock     Edge
	DockSize Unit
	DockMode DockMode

	Background string
	Border     float64
	Header     float64
	Class      []string

	OnCreate     func(w *WinBox)
	OnClose      func(w *WinBox, force bool) bool
	OnFocus      func(w *WinBox)
	OnBlur       func(w *WinBox)
	OnMove       func(w *WinBox, x, y float64)
	OnResize     func(w *WinBox, width, height float64)
	OnFullscreen func(w *WinBox)
	OnMaximize   func(w *WinBox)
	OnMinimize   func(w *WinBox)
	OnRestore    func(w *WinBox)
	OnHide       func(w *WinBox)
	OnShow       func(w *WinBox)
	OnLoad       func(w *WinBox)
	OnDock       func(w *WinBox, edge Edge)
	OnUndock     func(w *WinBox)
}

// WinBox is one window instance.
type WinBox struct {
	ID   string
	DOM  js.Value // the outer ".winbox" element
	Body js.Value // the ".wb-body" content element

	X, Y                float64
	Width, Height       float64
	MinWidth, MinHeight float64
	// MaxWidth and MaxHeight cap the window, or are zero for no cap — in which
	// case the limit is whatever the viewport allows at the time, recomputed as
	// the page changes size. They are not filled in with the viewport at
	// construction: a cap taken from how big the page was once outlives the
	// page it was measured from, and the window then refuses to be dragged any
	// larger after a zoom or a rotation even though there is room.
	MaxWidth, MaxHeight float64
	Top, Right          float64
	Bottom, Left        float64
	Header              float64
	Index               int
	Overflow            bool
	Title               string

	Min     bool
	Max     bool
	Full    bool
	Hidden  bool
	Focused bool

	// Callbacks may be replaced at any time after creation.
	OnClose      func(w *WinBox, force bool) bool
	OnFocus      func(w *WinBox)
	OnBlur       func(w *WinBox)
	OnMove       func(w *WinBox, x, y float64)
	OnResize     func(w *WinBox, width, height float64)
	OnFullscreen func(w *WinBox)
	OnMaximize   func(w *WinBox)
	OnMinimize   func(w *WinBox)
	OnRestore    func(w *WinBox)
	OnHide       func(w *WinBox)
	OnShow       func(w *WinBox)
	OnLoad       func(w *WinBox)
	OnDock       func(w *WinBox, edge Edge)
	OnUndock     func(w *WinBox)

	// win is the window in package wm that holds the state above. The
	// exported fields mirror it: they are copied in before every call into
	// wm and out again after it, and around every callback, so a program
	// reads and writes them exactly as it did before the split.
	win   *wm.Window
	funcs []js.Func
}

// mgr holds every window on the page.
var mgr = wm.NewManager(0, 0)

func (w *WinBox) pushTo(c *wm.Window) {
	c.ID = w.ID
	c.X, c.Y, c.Width, c.Height = w.X, w.Y, w.Width, w.Height
	c.MinWidth, c.MinHeight, c.MaxWidth, c.MaxHeight = w.MinWidth, w.MinHeight, w.MaxWidth, w.MaxHeight
	c.Top, c.Right, c.Bottom, c.Left = w.Top, w.Right, w.Bottom, w.Left
	c.Header, c.Index, c.Overflow, c.Title = w.Header, w.Index, w.Overflow, w.Title
	c.Min, c.Max, c.Full, c.Hidden, c.Focused = w.Min, w.Max, w.Full, w.Hidden, w.Focused
}

func (w *WinBox) pullFrom(c *wm.Window) {
	w.ID = c.ID
	w.X, w.Y, w.Width, w.Height = c.X, c.Y, c.Width, c.Height
	w.MinWidth, w.MinHeight, w.MaxWidth, w.MaxHeight = c.MinWidth, c.MinHeight, c.MaxWidth, c.MaxHeight
	w.Top, w.Right, w.Bottom, w.Left = c.Top, c.Right, c.Bottom, c.Left
	w.Header, w.Index, w.Overflow, w.Title = c.Header, c.Index, c.Overflow, c.Title
	w.Min, w.Max, w.Full, w.Hidden, w.Focused = c.Min, c.Max, c.Full, c.Hidden, c.Focused
}

func pushAll() {
	for _, c := range mgr.Stack() {
		if w, ok := c.Host.(*WinBox); ok {
			w.pushTo(c)
		}
	}
}

func pullAll() {
	for _, c := range mgr.Stack() {
		if w, ok := c.Host.(*WinBox); ok {
			w.pullFrom(c)
		}
	}
}

// run calls into wm with the exported fields of every window copied in, and
// copies them back out afterwards. A window that never came from New, such
// as a test double, has nothing behind it and is left alone.
func (w *WinBox) run(fn func(c *wm.Window)) {
	c := w.win
	if c == nil {
		return
	}
	pushAll()
	w.pushTo(c)
	fn(c)
	pullAll()
	w.pullFrom(c)
}

// callback runs a program's callback with the exported fields current.
func callback(fn func()) {
	pullAll()
	fn()
	pushAll()
}

// coreOptions turns the DOM options into wm's, with every callback bound to
// the WinBox one of the same name, read at the time it fires so a program
// may replace it at any time.
func (w *WinBox) coreOptions(opts *Options) *wm.Options {
	return &wm.Options{
		ID: opts.ID, Index: opts.Index, Title: opts.Title,
		Width: opts.Width, Height: opts.Height,
		MinWidth: opts.MinWidth, MinHeight: opts.MinHeight,
		MaxWidth: opts.MaxWidth, MaxHeight: opts.MaxHeight,
		Overflow: opts.Overflow, Autosize: opts.Autosize,
		X: opts.X, Y: opts.Y,
		Top: opts.Top, Left: opts.Left, Bottom: opts.Bottom, Right: opts.Right,
		Min: opts.Min, Max: opts.Max, Hidden: opts.Hidden, Modal: opts.Modal,
		Dock: opts.Dock, DockSize: opts.DockSize, DockMode: opts.DockMode,
		Border: opts.Border, Header: opts.Header, Class: opts.Class,
		Host: w,

		OnClose: func(_ *wm.Window, force bool) bool {
			cancel := false
			if w.OnClose != nil {
				callback(func() { cancel = w.OnClose(w, force) })
			}
			return cancel
		},
		OnFocus:      w.fire(func() func(*WinBox) { return w.OnFocus }),
		OnBlur:       w.fire(func() func(*WinBox) { return w.OnBlur }),
		OnFullscreen: w.fire(func() func(*WinBox) { return w.OnFullscreen }),
		OnMaximize:   w.fire(func() func(*WinBox) { return w.OnMaximize }),
		OnMinimize:   w.fire(func() func(*WinBox) { return w.OnMinimize }),
		OnRestore:    w.fire(func() func(*WinBox) { return w.OnRestore }),
		OnHide:       w.fire(func() func(*WinBox) { return w.OnHide }),
		OnShow:       w.fire(func() func(*WinBox) { return w.OnShow }),
		OnUndock:     w.fire(func() func(*WinBox) { return w.OnUndock }),
		OnMove: func(_ *wm.Window, x, y float64) {
			if w.OnMove != nil {
				callback(func() { w.OnMove(w, x, y) })
			}
		},
		OnResize: func(_ *wm.Window, width, height float64) {
			if w.OnResize != nil {
				callback(func() { w.OnResize(w, width, height) })
			}
		},
		OnDock: func(_ *wm.Window, edge Edge) {
			if w.OnDock != nil {
				callback(func() { w.OnDock(w, edge) })
			}
		},
	}
}

func (w *WinBox) fire(field func() func(*WinBox)) func(*wm.Window) {
	return func(*wm.Window) {
		if fn := field(); fn != nil {
			callback(func() { fn(w) })
		}
	}
}

// New creates and shows a new window. A nil opts creates a default window.
func New(opts *Options) *WinBox {
	if opts == nil {
		opts = &Options{}
	}

	if !body.Truthy() {
		setup()
	}

	w := &WinBox{}
	w.DOM = template(opts.Template)

	className := "winbox"
	if len(opts.Class) > 0 {
		className += " " + strings.Join(opts.Class, " ")
	}
	if opts.Modal {
		className += " modal"
	}
	w.DOM.Set("className", className)

	w.Body = getByClass(w.DOM, "wb-body")

	if opts.Background != "" {
		w.SetBackground(opts.Background)
	}

	border := opts.Border
	if border != 0 {
		setStyle(w.Body, "margin", px(border))
	}

	if opts.Header != 0 {
		node := getByClass(w.DOM, "wb-header")
		h := px(opts.Header)
		setStyle(node, "height", h)
		setStyle(node, "line-height", h)
		setStyle(w.Body, "top", h)
	}

	if opts.Title != "" {
		setText(getByClass(w.DOM, "wb-title"), opts.Title)
	}

	if opts.Icon != "" {
		w.SetIcon(opts.Icon)
	}

	if opts.Mount.Truthy() {
		w.Mount(opts.Mount)
	} else if opts.HTML != "" {
		w.Body.Set("innerHTML", opts.HTML)
	} else if opts.URL != "" {
		w.OnLoad = opts.OnLoad
		w.setURL(opts.URL)
	}

	co := w.coreOptions(opts)
	if opts.Autosize {
		root := opts.Root
		if !root.Truthy() {
			root = body
		}
		root.Call("appendChild", w.Body)
		co.ContentWidth = w.Body.Get("clientWidth").Float()
		co.ContentHeight = w.Body.Get("clientHeight").Float()
		w.DOM.Call("appendChild", w.Body)
	}

	w.OnClose = opts.OnClose
	w.OnFocus = opts.OnFocus
	w.OnBlur = opts.OnBlur
	w.OnMove = opts.OnMove
	w.OnResize = opts.OnResize
	w.OnFullscreen = opts.OnFullscreen
	w.OnMaximize = opts.OnMaximize
	w.OnMinimize = opts.OnMinimize
	w.OnRestore = opts.OnRestore
	w.OnHide = opts.OnHide
	w.OnShow = opts.OnShow
	w.OnDock = opts.OnDock
	w.OnUndock = opts.OnUndock
	if w.OnLoad == nil {
		w.OnLoad = opts.OnLoad
	}

	pushAll()
	w.win = mgr.Open(co, (*surface)(w))
	pullAll()

	w.DOM.Set("id", w.ID)
	w.DOM.Set("winbox", w.ID)

	register(w)

	root := opts.Root
	if !root.Truthy() {
		root = body
	}
	root.Call("appendChild", w.DOM)

	if opts.OnCreate != nil {
		opts.OnCreate(w)
	}

	return w
}

// Window returns the window in package wm behind this one.
func (w *WinBox) Window() *wm.Window { return w.win }

// Mount moves the given DOM element into the window body. The element's
// original parent is remembered so Unmount can put it back.
func (w *WinBox) Mount(src js.Value) *WinBox {
	// handles mounting over
	w.Unmount()

	if !src.Get("_backstore").Truthy() {
		src.Set("_backstore", src.Get("parentNode"))
	}
	w.Body.Set("textContent", "")
	w.Body.Call("appendChild", src)

	return w
}

// Unmount moves the mounted element back to its original parent, or to
// dest when given.
func (w *WinBox) Unmount(dest ...js.Value) *WinBox {
	node := w.Body.Get("firstChild")

	if node.Truthy() {
		var d js.Value
		if len(dest) > 0 {
			d = dest[0]
		}
		root := d
		if !root.Truthy() {
			root = node.Get("_backstore")
		}
		if root.Truthy() {
			root.Call("appendChild", node)
		}
		if d.Truthy() {
			node.Set("_backstore", d)
		} else {
			node.Set("_backstore", js.Undefined())
		}
	}

	return w
}

// SetTitle sets the titlebar text.
func (w *WinBox) SetTitle(title string) *WinBox {
	w.Title = title
	if w.win != nil {
		w.win.Title = title
	}
	node := getByClass(w.DOM, "wb-title")
	setText(node, title)
	return w
}

// SetIcon sets the titlebar icon from an image URL (data URIs work too).
func (w *WinBox) SetIcon(src string) *WinBox {
	img := getByClass(w.DOM, "wb-icon")
	setStyle(img, "background-image", "url("+src+")")
	setStyle(img, "display", "inline-block")
	return w
}

// SetBackground sets the window background (any CSS background value).
func (w *WinBox) SetBackground(background string) *WinBox {
	setStyle(w.DOM, "background", background)
	return w
}

// SetURL loads a URL into the window body via an iframe. The window's
// OnLoad callback (if any) fires when a newly created iframe finished
// loading.
func (w *WinBox) SetURL(url string) *WinBox {
	return w.setURL(url)
}

func (w *WinBox) setURL(url string) *WinBox {
	node := w.Body.Get("firstChild")

	if node.Truthy() && strings.EqualFold(node.Get("tagName").String(), "iframe") {
		node.Set("src", url)
	} else {
		w.Body.Set("innerHTML", `<iframe src="`+url+`"></iframe>`)
		if w.OnLoad != nil {
			f := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
				if w.OnLoad != nil {
					w.OnLoad(w)
				}
				return nil
			})
			w.funcs = append(w.funcs, f)
			w.Body.Get("firstChild").Set("onload", f)
		}
	}

	return w
}

// Focus brings the window to front and marks it focused.
func (w *WinBox) Focus() *WinBox {
	w.run(func(c *wm.Window) { c.Focus() })
	return w
}

// Blur removes focus from the window.
func (w *WinBox) Blur() *WinBox {
	w.run(func(c *wm.Window) { c.Blur() })
	return w
}

// Hide makes the window invisible without closing it.
func (w *WinBox) Hide() *WinBox {
	w.run(func(c *wm.Window) { c.Hide() })
	return w
}

// Show makes a hidden window visible again.
func (w *WinBox) Show() *WinBox {
	w.run(func(c *wm.Window) { c.Show() })
	return w
}

// Minimize collapses the window into the taskbar area at the bottom.
func (w *WinBox) Minimize() *WinBox {
	w.run(func(c *wm.Window) { c.Minimize() })
	return w
}

// Restore returns a minimized or maximized window to its normal state.
func (w *WinBox) Restore() *WinBox {
	w.run(func(c *wm.Window) { c.Restore() })
	return w
}

// Maximize expands the window to fill the viewport (minus Top/Right/
// Bottom/Left offsets).
func (w *WinBox) Maximize() *WinBox {
	w.run(func(c *wm.Window) { c.Maximize() })
	return w
}

// Fullscreen toggles browser fullscreen on the window body.
func (w *WinBox) Fullscreen() *WinBox {
	w.run(func(c *wm.Window) { c.Fullscreen() })
	return w
}

// Close removes the window. When the OnClose callback returns true the
// close is canceled; Close then returns true. Pass force to signal the
// callback that closing must not be prevented. Closing twice does nothing,
// as a host may close from both a button and an event.
func (w *WinBox) Close(force bool) bool {
	if w.win == nil || !w.DOM.Truthy() {
		return false
	}
	var canceled bool
	w.run(func(c *wm.Window) { canceled = c.Close(force) })
	return canceled
}

// Move sets the window position. Zero-value Units re-apply the stored
// position (useful after changing X/Y directly).
func (w *WinBox) Move(x, y Unit) *WinBox {
	w.run(func(c *wm.Window) { c.Move(x, y) })
	return w
}

// Resize sets the window size. Zero-value Units re-apply the stored size
// (useful after changing Width/Height directly).
func (w *WinBox) Resize(width, height Unit) *WinBox {
	w.run(func(c *wm.Window) { c.Resize(width, height) })
	return w
}

// applyPos re-applies the stored position (the JS move() no-arg path).
func (w *WinBox) applyPos() { w.Move(Unit{}, Unit{}) }

// applySize re-applies the stored size (the JS resize() no-arg path).
func (w *WinBox) applySize() { w.Resize(Unit{}, Unit{}) }

// moveRaw positions the window without touching the stored X/Y
// (the JS move(x, y, true) path).
func (w *WinBox) moveRaw(x, y float64) {
	w.run(func(c *wm.Window) { c.MoveRaw(x, y) })
}

// resizeRaw sizes the window without touching the stored Width/Height
// (the JS resize(w, h, true) path).
func (w *WinBox) resizeRaw(width, height float64) {
	w.run(func(c *wm.Window) { c.ResizeRaw(width, height) })
}

// AddControl adds a custom button to the titlebar controls.
func (w *WinBox) AddControl(control Control) *WinBox {
	node := document.Call("createElement", "span")
	icons := getByClass(w.DOM, "wb-control")

	if control.Class != "" {
		node.Set("className", control.Class)
	}
	if control.Image != "" {
		setStyle(node, "background-image", "url("+control.Image+")")
	}
	if control.Click != nil {
		click := control.Click
		f := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
			var ev js.Value
			if len(args) > 0 {
				ev = args[0]
			}
			click(ev, w)
			return nil
		})
		w.funcs = append(w.funcs, f)
		node.Set("onclick", f)
	}

	icons.Call("insertBefore", node, icons.Get("childNodes").Index(control.Index))

	return w
}

// RemoveControl removes the first titlebar control matching the given
// class name.
func (w *WinBox) RemoveControl(class string) *WinBox {
	control := getByClass(w.DOM, class)
	if control.Truthy() {
		control.Call("remove")
	}
	return w
}

// AddClass adds a CSS class to the window element. Built-in modifiers:
// no-min, no-max, no-full, no-close, no-resize, no-move, no-header,
// no-animation, no-shadow.
func (w *WinBox) AddClass(class string) *WinBox {
	if w.win == nil {
		addClass(w.DOM, class)
		return w
	}
	w.win.AddClass(class)
	return w
}

// RemoveClass removes a CSS class from the window element.
func (w *WinBox) RemoveClass(class string) *WinBox {
	if w.win == nil {
		removeClass(w.DOM, class)
		return w
	}
	w.win.RemoveClass(class)
	return w
}

// HasClass reports whether the window element has the given CSS class.
func (w *WinBox) HasClass(class string) bool {
	return hasClass(w.DOM, class)
}

// ToggleClass toggles a CSS class on the window element.
func (w *WinBox) ToggleClass(class string) *WinBox {
	if w.HasClass(class) {
		return w.RemoveClass(class)
	}
	return w.AddClass(class)
}

func px(v float64) string { return fmt.Sprintf("%vpx", v) }

// surface is the DOM side of a window: what wm changes, written to the
// element.
type surface WinBox

func (s *surface) Place(_ *wm.Window, x, y float64) {
	setStyle(s.DOM, "left", px(x))
	setStyle(s.DOM, "top", px(y))
}

func (s *surface) Size(_ *wm.Window, width, height float64) {
	setStyle(s.DOM, "width", px(width))
	setStyle(s.DOM, "height", px(height))
}

func (s *surface) Class(c *wm.Window, name string, on bool) {
	if on {
		addClass(s.DOM, name)
	} else {
		removeClass(s.DOM, name)
	}
	// A minimized window shows its title as a tooltip.
	if name == "min" {
		if on {
			s.DOM.Set("title", c.Title)
		} else {
			s.DOM.Set("title", "")
		}
	}
}

func (s *surface) Raise(_ *wm.Window, index int) {
	setStyle(s.DOM, "z-index", fmt.Sprintf("%d", index))
}

func (s *surface) HasClass(_ *wm.Window, name string) bool {
	return s.DOM.Truthy() && hasClass(s.DOM, name)
}

func (s *surface) Remove(c *wm.Window) {
	w := (*WinBox)(s)
	w.pullFrom(c)
	w.Unmount()
	w.DOM.Call("remove")
	w.DOM.Set("textContent", "")
	w.DOM.Set("winbox", js.Null())

	for _, f := range w.funcs {
		f.Release()
	}
	w.funcs = nil

	w.Body = js.Value{}
	w.DOM = js.Value{}
}

func (s *surface) FullscreenEnter(*wm.Window) {
	// requestFullscreen runs async and returns a promise; the state is set
	// after it was fired, since a browser without proper fullscreen support
	// may bypass it silently.
	if prefixRequest != "" {
		s.Body.Call(prefixRequest)
	}
}

func (s *surface) FullscreenExit() {
	// exitFullscreen runs async and returns a promise; the important part is
	// that the promise callback runs before "onresize" fires.
	document.Call(prefixExit)
}

func (s *surface) FullscreenActive() bool { return hasFullscreen() }
