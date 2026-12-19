package glterm

// The terminal's own input events. A window layer (Gio, on the desktop and
// the phone) translates its events into these, so nothing here depends on
// which one it is.

// Mods is the modifier keys held.
type Mods uint8

// The modifiers.
const (
	Shift Mods = 1 << iota
	Ctrl
	Alt
	Meta
	// Keypad marks a key on the numeric keypad. A window that can tell sets it
	// only while a surface shows, and the surface gets the key instead of text.
	Keypad
)

// Key is a key that is not a character.
type Key int

// The named keys.
const (
	KeyNone Key = iota
	KeyEnter
	KeyEscape
	KeyBackspace
	KeyTab
	KeyInsert
	KeyDelete
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyLeft
	KeyUp
	KeyRight
	KeyDown
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
)

// KeyEvent is a key press: a named Key, or a Rune with Key left KeyNone.
// Typed text without Ctrl or Alt comes as Terminal.Text instead.
type KeyEvent struct {
	Key  Key
	Rune rune
	Mods Mods
}

// Button is a mouse button, or a step of the wheel.
type Button int

// The buttons.
const (
	ButtonNone Button = iota
	ButtonLeft
	ButtonMiddle
	ButtonRight
	WheelUp
	WheelDown
)

// Action is what a mouse event is.
type Action int

// The actions. A wheel step is a Press of WheelUp or WheelDown.
const (
	Press Action = iota
	Release
	Move
)

// MouseEvent is the pointer at (X, Y), in pixels. Lines is how many lines a
// wheel step scrolls, and 0 means the usual 3. Scroll is how far, in pixels
// down or right, the wheel moved when the window knows it, and 0 for a
// notch of a mouse that does not say.
type MouseEvent struct {
	X, Y   float32
	Button Button
	Action Action
	Mods   Mods
	Lines  int
	Scroll float32
}

// PinchPhase is where a pinch is: its start, a move of its fingers, or its
// end.
type PinchPhase int

// The phases.
const (
	PinchStart PinchPhase = iota
	PinchMove
	PinchEnd
)

// PinchEvent is two fingers on a surface: their middle at (X, Y) in pixels
// and Dist pixels apart. At PinchStart the press of the first finger, sent
// as a pointer, is void, and no release follows it.
type PinchEvent struct {
	Phase PinchPhase
	X, Y  float32
	Dist  float32
}
