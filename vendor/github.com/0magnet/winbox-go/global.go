//go:build js && wasm

package winbox

import (
	"strings"
	"syscall/js"
	"time"

	"github.com/0magnet/winbox-go/wm"
)

var (
	body          js.Value
	prefixRequest string
	prefixExit    string
	windowClicked bool
)

// Stack returns all open windows in stacking order (last = topmost).
func Stack() []*WinBox {
	out := make([]*WinBox, 0, len(mgr.Stack()))
	for _, c := range mgr.Stack() {
		if w, ok := c.Host.(*WinBox); ok {
			out = append(out, w)
		}
	}
	return out
}

// Manager returns the window manager behind every window on the page.
func Manager() *wm.Manager { return mgr }

func setup() {
	body = document.Get("body")

	InjectCSS()

	obj := js.Global().Get("Object")
	eventOptions = obj.New()
	eventOptions.Set("capture", true)
	eventOptions.Set("passive", false)
	eventOptionsPassive = obj.New()
	eventOptionsPassive.Set("capture", true)
	eventOptionsPassive.Set("passive", true)
	captureTrue = js.ValueOf(true)

	for _, prefix := range []string{
		"requestFullscreen",
		"msRequestFullscreen",
		"webkitRequestFullscreen",
		"mozRequestFullscreen",
	} {
		if body.Get(prefix).Truthy() {
			prefixRequest = prefix
			break
		}
	}

	if prefixRequest != "" {
		prefixExit = prefixRequest
		prefixExit = strings.Replace(prefixExit, "request", "exit", 1)
		prefixExit = strings.Replace(prefixExit, "mozRequest", "mozCancel", 1)
		prefixExit = strings.Replace(prefixExit, "Request", "Exit", 1)
	}

	addListener(window, "resize", js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		doc := document.Get("documentElement")
		pushAll()
		mgr.SetViewport(doc.Get("clientWidth").Float(), doc.Get("clientHeight").Float())
		pullAll()
		return nil
	}), js.Undefined())

	// Clicks inside framed windows raise them. See wireFrameFocus.
	wireFrameFocus()

	addListener(body, "mousedown", js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		windowClicked = false
		return nil
	}), captureTrue)

	addListener(body, "mousedown", js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		if !windowClicked {
			if f := mgr.Focused(); f != nil {
				if w, ok := f.Host.(*WinBox); ok {
					w.Blur()
				}
			}
		}
		return nil
	}), js.Undefined())

	initRoot()
}

// initRoot reads the viewport size without re-placing anything.
func initRoot() {
	doc := document.Get("documentElement")
	mgr.Width = doc.Get("clientWidth").Float()
	mgr.Height = doc.Get("clientHeight").Float()
}

func register(w *WinBox) {
	for _, p := range []wm.Part{wm.PartTitle, wm.PartN, wm.PartS, wm.PartW, wm.PartE, wm.PartNW, wm.PartNE, wm.PartSE, wm.PartSW} {
		addWindowListener(w, p)
	}

	for _, p := range []wm.Part{wm.PartMin, wm.PartMax, wm.PartClose} {
		w.listen(getByClass(w.DOM, "wb-"+p.String()), "click", func(event js.Value) {
			preventEvent(event, false)
			w.run(func(c *wm.Window) { c.Click(p) })
		}, js.Undefined())
	}

	if prefixRequest != "" {
		w.listen(getByClass(w.DOM, "wb-full"), "click", func(event js.Value) {
			preventEvent(event, false)
			w.run(func(c *wm.Window) { c.Click(wm.PartFull) })
		}, js.Undefined())
	} else {
		w.AddClass("no-full")
	}

	w.listen(w.DOM, "mousedown", func(event js.Value) {
		windowClicked = true
	}, captureTrue)

	w.listen(w.Body, "mousedown", func(event js.Value) {
		// stop propagation would disable global listeners used inside window
		// contents; use event bubbling so the other click listeners can skip
		// this handler
		w.Focus()
	}, captureTrue)
}

// listen wraps fn in a js.Func, attaches it and tracks it for release on close.
func (w *WinBox) listen(node js.Value, event string, fn func(event js.Value), opt js.Value) {
	f := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		var ev js.Value
		if len(args) > 0 {
			ev = args[0]
		}
		fn(ev)
		return nil
	})
	w.funcs = append(w.funcs, f)
	addListener(node, event, f, opt)
}

// addWindowListener wires the title bar or one resize handle to wm: a press
// starts a grab there, and the window's mousemove and mouseup carry it on
// and end it.
func addWindowListener(w *WinBox, part wm.Part) {
	node := getByClass(w.DOM, "wb-"+part.String())
	if !node.Truthy() {
		return
	}

	var touch bool
	var finger int // the touch that grabs, whatever other fingers do
	var mousemoveFn, mouseupFn js.Func

	mousemoveFn = js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		event := args[0]
		preventEvent(event, false)

		if touch {
			if event = touchOf(event.Get("touches"), finger); !event.Truthy() {
				return nil
			}
		}
		x, y := event.Get("pageX").Float(), event.Get("pageY").Float()
		w.run(func(c *wm.Window) { c.GrabMove(x, y) })
		return nil
	})

	mouseupFn = js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		if touch && !touchOf(args[0].Get("changedTouches"), finger).Truthy() {
			return nil // another finger's
		}
		preventEvent(args[0], false)
		removeClass(body, "wb-lock")
		if w.win != nil {
			w.win.GrabEnd()
		}

		if touch {
			removeListener(window, "touchmove", mousemoveFn, eventOptionsPassive)
			removeListener(window, "touchend", mouseupFn, eventOptionsPassive)
			removeListener(window, "touchcancel", mouseupFn, eventOptionsPassive)
			touch = false
		} else {
			removeListener(window, "mousemove", mousemoveFn, eventOptionsPassive)
			removeListener(window, "mouseup", mouseupFn, eventOptionsPassive)
		}
		return nil
	})

	mousedownFn := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		event := args[0]

		// A press on a control that lives in the title bar, a tab or a button,
		// is that control's, not the start of a drag. Leave the event alone so
		// it reaches the control and its click can form; raising the window is
		// still right.
		if t := event.Get("target"); t.Truthy() && pressIsOwned(t, node) {
			w.Focus()
			return nil
		}

		// prevent the full iteration through the fallback chain of a touch
		// event (touch > mouse > click)
		preventEvent(event, true)

		if touch {
			return nil // a second finger, while the first grabs
		}
		pt := event
		touches := event.Get("changedTouches")
		touched := touches.Truthy() && touches.Index(0).Truthy()
		if touched {
			pt = touches.Index(0)
		}
		x, y := pt.Get("pageX").Float(), pt.Get("pageY").Float()

		var grab bool
		w.run(func(c *wm.Window) { grab = c.Press(part, x, y, time.Now()) })
		if !grab {
			return nil
		}

		addClass(body, "wb-lock")
		if touched {
			touch, finger = true, pt.Get("identifier").Int()
			addListener(window, "touchmove", mousemoveFn, eventOptionsPassive)
			addListener(window, "touchend", mouseupFn, eventOptionsPassive)
			addListener(window, "touchcancel", mouseupFn, eventOptionsPassive)
		} else {
			addListener(window, "mousemove", mousemoveFn, eventOptionsPassive)
			addListener(window, "mouseup", mouseupFn, eventOptionsPassive)
		}
		return nil
	})

	w.funcs = append(w.funcs, mousemoveFn, mouseupFn, mousedownFn)

	addListener(node, "mousedown", mousedownFn, eventOptions)
	addListener(node, "touchstart", mousedownFn, eventOptions)
}

// touchOf is the touch in touches whose identifier is finger, or null.
func touchOf(touches js.Value, finger int) js.Value {
	if !touches.Truthy() {
		return js.Null()
	}
	for i := range touches.Length() {
		if t := touches.Index(i); t.Get("identifier").Int() == finger {
			return t
		}
	}
	return js.Null()
}

func hasFullscreen() bool {
	return document.Get("fullscreen").Truthy() ||
		document.Get("fullscreenElement").Truthy() ||
		document.Get("webkitFullscreenElement").Truthy() ||
		document.Get("mozFullScreenElement").Truthy()
}

// Frames are made inert for the length of a drag by CSS, not by an overlay:
// "body.wb-lock iframe { pointer-events: none }" in winbox.css, with wb-lock
// added on mousedown and removed on mouseup. That is what keeps a pointer with
// the button down from being captured by a frame — which would otherwise take
// the mouseup with it and strand the drag.
//
// A viewport-covering shield element was added here for that job and removed
// again: it duplicated this rule, and because it went up on mousedown it sat
// under the pointer before the click completed. Every tab button lives inside
// .wb-drag, so pressing one armed a drag and the mouseup landed on the sheet
// instead of the button — no tab switching, and no new tabs, anywhere.

// focusWindowOwning raises the window that contains el, if it is not already
// the focused one. Walks up from el because the click reaches us from inside a
// frame, which can sit any depth below the window body.
func focusWindowOwning(el js.Value) {
	for node := el; node.Truthy(); node = node.Get("parentElement") {
		stack := Stack()
		for i := len(stack) - 1; i >= 0; i-- {
			if w := stack[i]; w.DOM.Truthy() && w.DOM.Equal(node) {
				if !w.Focused {
					w.Focus()
				}
				return
			}
		}
	}
}

// wireFrameFocus makes a click INSIDE a frame raise the window holding it.
//
// A window whose content is an <iframe> could not be clicked to the front: a
// frame is its own browsing context, mousedown does not cross it, and the
// per-window body handler that raises a window therefore never fired. Only the
// title bar and the resize edges — which are the window's own DOM — worked, so
// a framed window looked like the one window you cannot click to the front.
//
// Focus is no substitute for the click. Moving into a frame does NOT fire blur
// on this window (measured: focusing a frame left window.onblur silent), and
// document.activeElement is already the frame whenever focus last landed there
// — so a poll of it raises windows nobody clicked.
//
// What does work, for a SAME-ORIGIN frame, is listening inside it: its document
// is reachable, and a capture-phase mousedown there is the click itself, with
// nothing inferred and nothing swallowed. Every frame the desk puts in a window
// is same-origin. A cross-origin frame stays as it was — unreachable by
// construction, and not a case this manager has.
//
// Frames are wired as they appear (windows open long after this runs, and a
// tab swaps its frame on navigation), so this observes the document and
// re-wires on each load. Wiring is marked on the element to keep a re-render
// from stacking listeners.
func wireFrameFocus() {
	onMouseDown := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		if len(args) > 0 && args[0].Truthy() {
			if t := args[0].Get("target"); t.Truthy() {
				// The frame element, not the target inside it: the target
				// belongs to the frame's document and has no parent chain
				// leading to the window.
				focusWindowOwning(this.Get("defaultView").Get("frameElement"))
				return nil
			}
		}
		return nil
	})

	attach := func(fr js.Value) {
		if !fr.Truthy() || fr.Get("__wbFocusWired").Truthy() {
			return
		}
		wire := js.FuncOf(func(js.Value, []js.Value) interface{} {
			doc := fr.Get("contentDocument")
			if !doc.Truthy() { // cross-origin, or not loaded yet
				return nil
			}
			addListener(doc, "mousedown", onMouseDown, captureTrue)
			return nil
		})
		addListener(fr, "load", wire, js.Undefined())
		fr.Set("__wbFocusWired", true)
		wire.Invoke() // already-loaded frames never fire load again
	}

	sweep := func() {
		frames := document.Call("getElementsByTagName", "iframe")
		for i := 0; i < frames.Get("length").Int(); i++ {
			attach(frames.Index(i))
		}
	}

	obs := js.Global().Get("MutationObserver")
	if obs.Truthy() {
		js.Global().Get("MutationObserver").New(js.FuncOf(func(js.Value, []js.Value) interface{} {
			sweep()
			return nil
		})).Call("observe", document.Get("documentElement"),
			map[string]interface{}{"childList": true, "subtree": true})
	}
	sweep()
}

// NoDragClass marks an element in a window's title bar that owns the presses
// on it and on everything inside it. The bar is the drag handle, and its
// mousedown listener runs in the capture phase — before anything a control
// placed in the bar could do — and stops the event, so a tab strip or a
// button put there could not be clicked: the press armed a window drag,
// the release fell wherever the window had moved to, and no click formed.
// A listener on the control cannot fix that from below; the drag handle
// has to know to stand aside, and this class is how it is told.
const NoDragClass = "wb-nodrag"

// pressIsOwned reports whether target sits under a NoDragClass element that
// is itself inside node, the drag handle. Walks parentNode rather than
// calling closest so it works on the fake DOM the tests use as well.
func pressIsOwned(target, node js.Value) bool {
	for n := target; n.Truthy() && !n.Equal(node); n = n.Get("parentNode") {
		if cl := n.Get("classList"); cl.Truthy() && cl.Call("contains", NoDragClass).Bool() {
			return true
		}
	}
	return false
}
