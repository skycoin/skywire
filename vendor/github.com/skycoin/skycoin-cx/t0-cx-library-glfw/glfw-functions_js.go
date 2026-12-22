package glfw

import (
	"syscall/js"
)

// The keys of GLFW this package names, https://www.glfw.org/docs/3.3/group__keys.html.
const (
	KeyUnknown   Key = -1
	KeySpace     Key = 32
	KeyTab       Key = 258
	KeyBackspace Key = 259
	KeyRight     Key = 262
	KeyUp        Key = 265
)

// keyCodes maps the code of a DOM KeyboardEvent, the place of the key on the
// keyboard as GLFW keys are, to the GLFW key.
var keyCodes = map[string]Key{
	"Space": 32, "Quote": 39, "Comma": 44, "Minus": 45, "Period": 46, "Slash": 47,
	"Digit0": 48, "Digit1": 49, "Digit2": 50, "Digit3": 51, "Digit4": 52,
	"Digit5": 53, "Digit6": 54, "Digit7": 55, "Digit8": 56, "Digit9": 57,
	"Semicolon": 59, "Equal": 61,
	"KeyA": 65, "KeyB": 66, "KeyC": 67, "KeyD": 68, "KeyE": 69, "KeyF": 70, "KeyG": 71,
	"KeyH": 72, "KeyI": 73, "KeyJ": 74, "KeyK": 75, "KeyL": 76, "KeyM": 77, "KeyN": 78,
	"KeyO": 79, "KeyP": 80, "KeyQ": 81, "KeyR": 82, "KeyS": 83, "KeyT": 84, "KeyU": 85,
	"KeyV": 86, "KeyW": 87, "KeyX": 88, "KeyY": 89, "KeyZ": 90,
	"BracketLeft": 91, "Backslash": 92, "BracketRight": 93, "Backquote": 96,
	"Escape": 256, "Enter": 257, "Tab": 258, "Backspace": 259, "Insert": 260, "Delete": 261,
	"ArrowRight": 262, "ArrowLeft": 263, "ArrowDown": 264, "ArrowUp": 265,
	"PageUp": 266, "PageDown": 267, "Home": 268, "End": 269,
	"CapsLock": 280, "ScrollLock": 281, "NumLock": 282, "PrintScreen": 283, "Pause": 284,
	"F1": 290, "F2": 291, "F3": 292, "F4": 293, "F5": 294, "F6": 295,
	"F7": 296, "F8": 297, "F9": 298, "F10": 299, "F11": 300, "F12": 301,
	"Numpad0": 320, "Numpad1": 321, "Numpad2": 322, "Numpad3": 323, "Numpad4": 324,
	"Numpad5": 325, "Numpad6": 326, "Numpad7": 327, "Numpad8": 328, "Numpad9": 329,
	"NumpadDecimal": 330, "NumpadDivide": 331, "NumpadMultiply": 332, "NumpadSubtract": 333,
	"NumpadAdd": 334, "NumpadEnter": 335, "NumpadEqual": 336,
	"ShiftLeft": 340, "ControlLeft": 341, "AltLeft": 342, "MetaLeft": 343,
	"ShiftRight": 344, "ControlRight": 345, "AltRight": 346, "MetaRight": 347, "ContextMenu": 348,
}

// VIOLATION: state outside a value passed in. Owner: t0-cx-library-glfw;
// GetTime of GLFW counts from Init, which takes no value.
var timeStartMilliseconds float64

// Init starts the clock of GetTime.
func Init() error {
	timeStartMilliseconds = js.Global().Get("performance").Call("now").Float()
	return nil
}

// GetTime returns the seconds since Init.
func GetTime() float64 {
	return (js.Global().Get("performance").Call("now").Float() - timeStartMilliseconds) / 1000
}

// PollEvents runs the callbacks of the DOM events that came since the last
// call, on the program's goroutine.
func PollEvents() {
	for _, window := range windowsOpen {
		events := window.WindowEventsPending
		window.WindowEventsPending = nil
		for _, event := range events {
			event()
		}
	}
}

// WindowHint does nothing, see Hint.
func WindowHint(target Hint, hint int) {}

// SwapInterval does nothing. SwapBuffers always waits for the next frame.
func SwapInterval(intervalFrames int) {}
