package glfw

import (
	"errors"
	"slices"
	"syscall/js"
)

// Window is a canvas of the page with a WebGL2 context. Its DOM events wait
// in WindowEventsPending until PollEvents runs their callbacks on the
// program's goroutine.
type Window struct {
	WindowCanvas         js.Value
	WindowContext        js.Value
	WindowCloseRequested bool
	WindowKeyActions     map[Key]Action
	WindowCursorX        float64
	WindowCursorY        float64
	// WindowPointerIdentifier is the pointerId of the touch or pen that sent
	// the event being called back, or -1 for the mouse.
	WindowPointerIdentifier int64
	WindowEventsPending     []func()
	// WindowListeners are kept so the DOM can call them for the life of the
	// program. The page gives each run a new canvas, which drops them.
	WindowListeners     []js.Func
	WindowFrameReady    chan struct{}
	WindowFrameCallback js.Func

	WindowKeyCallback             func(w *Window, key Key, scancode int, action Action, mods ModifierKey)
	WindowCursorPositionCallback  func(w *Window, x float64, y float64)
	WindowMouseButtonCallback     func(w *Window, button MouseButton, action Action, mods ModifierKey)
	WindowFramebufferSizeCallback func(w *Window, width int, height int)
	WindowSizeCallback            func(w *Window, width int, height int)
	WindowPositionCallback        func(w *Window, x int, y int)
	WindowScrollCallback          func(w *Window, xoff float64, yoff float64)
}

// CanvasProperty is the property of globalThis that names the canvas a
// window draws on. Without it the canvas is the element with the id
// CanvasElementIdentifier, or a new canvas at the end of the page.
const (
	CanvasProperty          = "cxfxCanvas"
	CanvasElementIdentifier = "cxfx-canvas"
	// CanvasCloseEvent is the DOM event that asks the window to close, so
	// ShouldClose returns true, as the close button of a desktop window does.
	CanvasCloseEvent = "cxfxclose"
)

// CreateWindow returns a window on the canvas of the page, width by height
// pixels. It fails in a Worker, which has no page.
func CreateWindow(width, height int, title string, monitor *Monitor, share *Window) (*Window, error) {
	document := js.Global().Get("document")
	if document.IsUndefined() {
		return nil, errors.New("glfw.CreateWindow: no page to draw on, a GL program runs on the page thread and not in a Worker")
	}
	canvas := js.Global().Get(CanvasProperty)
	if canvas.IsUndefined() || canvas.IsNull() {
		canvas = document.Call("getElementById", CanvasElementIdentifier)
	}
	if canvas.IsNull() {
		canvas = document.Call("createElement", "canvas")
		canvas.Set("id", CanvasElementIdentifier)
		document.Get("body").Call("appendChild", canvas)
	}
	canvas.Set("width", width)
	canvas.Set("height", height)
	canvas.Set("title", title)
	canvas.Set("tabIndex", 0)
	window := &Window{
		WindowCanvas:     canvas,
		WindowKeyActions: map[Key]Action{},
		WindowFrameReady: make(chan struct{}, 1),
	}
	window.WindowFrameCallback = js.FuncOf(func(this js.Value, arguments []js.Value) any {
		select {
		case window.WindowFrameReady <- struct{}{}:
		default:
		}
		return nil
	})
	window.windowListen("keydown", window.windowKeyEvent)
	window.windowListen("keyup", window.windowKeyEvent)
	canvas.Get("style").Set("touchAction", "none")
	window.windowListen("pointermove", window.windowMouseMoveEvent)
	window.windowListen("pointerdown", window.windowMouseButtonEvent)
	window.windowListen("pointerup", window.windowMouseButtonEvent)
	window.windowListen("pointercancel", window.windowMouseButtonEvent)
	window.windowListen("wheel", window.windowWheelEvent)
	window.windowListen("contextmenu", func(event js.Value) { event.Call("preventDefault") })
	window.windowListen(CanvasCloseEvent, func(event js.Value) { window.WindowCloseRequested = true })
	canvas.Call("focus")
	windowsOpen = append(windowsOpen, window)
	return window, nil
}

// VIOLATION: state outside a value passed in. Owner: t0-cx-host-glfw;
// PollEvents of GLFW takes no window, so it reads the windows of the page.
var windowsOpen []*Window

func (window *Window) windowListen(eventName string, listener func(event js.Value)) {
	function := js.FuncOf(func(this js.Value, arguments []js.Value) any {
		listener(arguments[0])
		return nil
	})
	window.WindowListeners = append(window.WindowListeners, function)
	window.WindowCanvas.Call("addEventListener", eventName, function)
}

func (window *Window) windowKeyEvent(event js.Value) {
	key, known := keyCodes[event.Get("code").String()]
	if !known {
		key = KeyUnknown
	}
	if key == KeyTab || key == KeySpace || (key >= KeyRight && key <= KeyUp) || key == KeyBackspace {
		event.Call("preventDefault")
	}
	action := Release
	if event.Get("type").String() == "keydown" {
		action = Press
		if event.Get("repeat").Bool() {
			action = Repeat
		}
	}
	window.WindowKeyActions[key] = action
	if action == Repeat {
		window.WindowKeyActions[key] = Press
	}
	scancode := event.Get("keyCode").Int()
	modifiers := eventModifierKeys(event)
	window.WindowEventsPending = append(window.WindowEventsPending, func() {
		if window.WindowKeyCallback != nil {
			window.WindowKeyCallback(window, key, scancode, action, modifiers)
		}
	})
}

// eventPointerIdentifier is the pointerId of a touch or pen PointerEvent and
// -1 for the mouse, which GLFW has only one of.
func eventPointerIdentifier(event js.Value) int64 {
	if event.Get("pointerType").String() == "mouse" {
		return -1
	}
	return int64(event.Get("pointerId").Int())
}

func (window *Window) windowMouseMoveEvent(event js.Value) {
	x, y := event.Get("offsetX").Float(), event.Get("offsetY").Float()
	pointer := eventPointerIdentifier(event)
	window.WindowCursorX, window.WindowCursorY = x, y
	window.WindowEventsPending = append(window.WindowEventsPending, func() {
		if window.WindowCursorPositionCallback != nil {
			window.WindowPointerIdentifier = pointer
			window.WindowCursorPositionCallback(window, x, y)
		}
	})
}

// wheelDeltaModeScale turns the deltaY of a WheelEvent in pixels, lines or
// pages into the steps of a wheel notch, as the GLFW scroll offsets count.
var wheelDeltaModeScale = [...]float64{1.0 / 100, 1.0 / 3, 1}

// windowWheelEvent turns a wheel event into scroll offsets, positive y when
// the wheel turns away from the user as in GLFW, and keeps the page still.
func (window *Window) windowWheelEvent(event js.Value) {
	event.Call("preventDefault")
	scale := wheelDeltaModeScale[0]
	if mode := event.Get("deltaMode").Int(); mode >= 0 && mode < len(wheelDeltaModeScale) {
		scale = wheelDeltaModeScale[mode]
	}
	// GLFW scrolls up with a positive y, the DOM with a negative deltaY. 0 -
	// keeps a still axis +0 and not -0.
	x, y := 0-event.Get("deltaX").Float()*scale, 0-event.Get("deltaY").Float()*scale
	window.WindowEventsPending = append(window.WindowEventsPending, func() {
		if window.WindowScrollCallback != nil {
			window.WindowScrollCallback(window, x, y)
		}
	})
}

// mouseButtons maps the button of a DOM event, 0 left, 1 middle and 2 right,
// to GLFW, 0 left, 1 right and 2 middle.
var mouseButtons = [...]MouseButton{0, 2, 1}

func (window *Window) windowMouseButtonEvent(event js.Value) {
	window.WindowCanvas.Call("focus")
	domButton := event.Get("button").Int()
	button := MouseButton(domButton)
	if domButton < len(mouseButtons) {
		button = mouseButtons[domButton]
	}
	action := Release
	if event.Get("type").String() == "pointerdown" {
		action = Press
		// setPointerCapture throws for a pointer an event of the page made up,
		// and while the pointer is locked, which already sends all its events here.
		if event.Get("isTrusted").Bool() && !js.Global().Get("document").Get("pointerLockElement").Truthy() {
			window.WindowCanvas.Call("setPointerCapture", event.Get("pointerId"))
		}
	}
	modifiers := eventModifierKeys(event)
	pointer := eventPointerIdentifier(event)
	window.WindowCursorX, window.WindowCursorY = event.Get("offsetX").Float(), event.Get("offsetY").Float()
	window.WindowEventsPending = append(window.WindowEventsPending, func() {
		if window.WindowMouseButtonCallback != nil {
			window.WindowPointerIdentifier = pointer
			window.WindowMouseButtonCallback(window, button, action, modifiers)
		}
	})
}

func eventModifierKeys(event js.Value) ModifierKey {
	var modifiers ModifierKey
	if event.Get("shiftKey").Bool() {
		modifiers |= ModifierKeyShift
	}
	if event.Get("ctrlKey").Bool() {
		modifiers |= ModifierKeyControl
	}
	if event.Get("altKey").Bool() {
		modifiers |= ModifierKeyAlt
	}
	if event.Get("metaKey").Bool() {
		modifiers |= ModifierKeySuper
	}
	return modifiers
}

// MakeContextCurrent makes the WebGL2 context of the canvas current for
// t0-cx-host-webgl, through globalThis.cxfxContextCurrent.
func (window *Window) MakeContextCurrent() {
	if window.WindowContext.IsUndefined() {
		attributes := map[string]any{"alpha": false, "preserveDrawingBuffer": true, "antialias": true}
		window.WindowContext = window.WindowCanvas.Call("getContext", "webgl2", attributes)
	}
	js.Global().Set("cxfxContextCurrent", window.WindowContext)
}

// ShouldClose reports whether the page asked the window to close.
func (window *Window) ShouldClose() bool { return window.WindowCloseRequested }

// SetShouldClose sets what ShouldClose returns.
func (window *Window) SetShouldClose(closeRequested bool) {
	window.WindowCloseRequested = closeRequested
}

// SwapBuffers waits for the next animation frame, when the browser shows
// what the program drew. Waiting gives the page its event loop, so it draws
// and takes input while the program runs. A hidden page waits 16 ms.
func (window *Window) SwapBuffers() {
	if js.Global().Get("document").Get("hidden").Bool() {
		js.Global().Call("setTimeout", window.WindowFrameCallback, 16)
	} else {
		js.Global().Call("requestAnimationFrame", window.WindowFrameCallback)
	}
	<-window.WindowFrameReady
}

// GetKey returns the last action of key.
func (window *Window) GetKey(key Key) Action { return window.WindowKeyActions[key] }

// GetCursorPos returns the position of the mouse in the canvas.
func (window *Window) GetCursorPos() (float64, float64) {
	return window.WindowCursorX, window.WindowCursorY
}

// GetFramebufferSize returns the size of the canvas in pixels.
func (window *Window) GetFramebufferSize() (int, int) {
	return window.WindowCanvas.Get("width").Int(), window.WindowCanvas.Get("height").Int()
}

// GetSize returns the size of the canvas in pixels.
func (window *Window) GetSize() (int, int) { return window.GetFramebufferSize() }

// GetPos returns the position of the canvas in the page.
func (window *Window) GetPos() (int, int) {
	rectangle := window.WindowCanvas.Call("getBoundingClientRect")
	return rectangle.Get("left").Int(), rectangle.Get("top").Int()
}

// SetPos does nothing, the page places the canvas.
func (window *Window) SetPos(x, y int) {}

// GetContentScale returns 1, 1, see Monitor.GetContentScale.
func (window *Window) GetContentScale() (float32, float32) { return 1, 1 }

// SetInputMode does nothing, a canvas keeps the default input modes.
func (window *Window) SetInputMode(mode InputMode, modeValue int) {}

// SetMonitor asks the browser to show the canvas on the whole screen for a
// monitor and to leave the full screen for nil. The browser allows it only
// after a click or key of the user.
func (window *Window) SetMonitor(monitor *Monitor, x, y, width, height, refreshRate int) {
	document := js.Global().Get("document")
	var promise js.Value
	if monitor != nil {
		promise = window.WindowCanvas.Call("requestFullscreen")
	} else if !document.Get("fullscreenElement").IsNull() {
		promise = document.Call("exitFullscreen")
	}
	if promise.Type() == js.TypeObject {
		promise.Call("catch", js.Global().Get("Boolean"))
	}
}

// SetKeyCallback sets the function PollEvents calls for a key.
func (window *Window) SetKeyCallback(callback func(w *Window, key Key, scancode int, action Action, mods ModifierKey)) {
	window.WindowKeyCallback = callback
}

// SetCursorPosCallback sets the function PollEvents calls for a mouse move.
func (window *Window) SetCursorPosCallback(callback func(w *Window, x float64, y float64)) {
	window.WindowCursorPositionCallback = callback
}

// SetMouseButtonCallback sets the function PollEvents calls for a button.
func (window *Window) SetMouseButtonCallback(callback func(w *Window, button MouseButton, action Action, mods ModifierKey)) {
	window.WindowMouseButtonCallback = callback
}

// SetFramebufferSizeCallback keeps the callback. A canvas keeps its size.
func (window *Window) SetFramebufferSizeCallback(callback func(w *Window, width int, height int)) {
	window.WindowFramebufferSizeCallback = callback
}

// SetSizeCallback keeps the callback. A canvas keeps its size.
func (window *Window) SetSizeCallback(callback func(w *Window, width int, height int)) {
	window.WindowSizeCallback = callback
}

// SetScrollCallback sets the function PollEvents calls for a turn of the
// mouse wheel or a scroll of a touchpad.
func (window *Window) SetScrollCallback(callback func(w *Window, xoff float64, yoff float64)) {
	window.WindowScrollCallback = callback
}

// SetPosCallback keeps the callback. A canvas keeps its place.
func (window *Window) SetPosCallback(callback func(w *Window, x int, y int)) {
	window.WindowPositionCallback = callback
}

// Destroy ends the window. It drops its callbacks and waiting events, so the
// page can no longer reach the program. The canvas stays in the page.
func (window *Window) Destroy() {
	window.WindowCloseRequested = true
	window.WindowEventsPending = nil
	window.WindowKeyCallback = nil
	window.WindowCursorPositionCallback = nil
	window.WindowMouseButtonCallback = nil
	window.WindowFramebufferSizeCallback = nil
	window.WindowSizeCallback = nil
	window.WindowPositionCallback = nil
	window.WindowScrollCallback = nil
	windowsOpen = slices.DeleteFunc(windowsOpen, func(open *Window) bool { return open == window })
}
