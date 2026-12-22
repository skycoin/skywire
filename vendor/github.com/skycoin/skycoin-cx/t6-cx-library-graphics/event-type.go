//go:build cxfx

package graphics

const (
	AppNone EventType = iota
	AppStart
	AppStop
	AppKeyboard
	AppMouse
	AppFocusOn
	AppFocusOff
	AppFramebufferSize
	AppWindowSize
	AppWindowPosition
	AppPaint
	AppCursorPos   // TODO : to deprecate
	AppMouseButton // TODO : to deprecate
	AppScroll
	// AppEventCount is one past the last event type.
	AppEventCount
)

type EventType uint32
