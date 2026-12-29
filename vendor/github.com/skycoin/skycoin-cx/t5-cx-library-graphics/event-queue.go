//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-interpreter" // thin: only Callback; no depth gain
)

// cxfxAppCallbackSet records the CX function the events of eventType call and
// the window handle they pass. The compiler resolved the function, see #432.
func cxfxAppCallbackSet(prgrm *ast.CXProgram, eventType EventType, inputs []ast.CXValue) {
	runStateOf(prgrm).CxfxAppCallbackTable[eventType] = Callback{
		CallbackWindow:   inputs[0].I32Get(prgrm),
		CallbackFunction: ast.CXFunctionGid(inputs[1].I64Get(prgrm)),
		CallbackSet:      true,
	}
}

// cxfxAppCallbackCall calls the callback of eventType with the window handle
// and the count inputs after it that are already written to the scratch.
func cxfxAppCallbackCall(prgrm *ast.CXProgram, eventType EventType, count int) {
	callback := &runStateOf(prgrm).CxfxAppCallbackTable[eventType]
	if !callback.CallbackSet {
		return
	}
	cxfxCallbackInputsI32(prgrm, 0, callback.CallbackWindow)
	interpreter.Callback(prgrm, callback.CallbackFunction, runStateOf(prgrm).CxfxCallbackInputs[:count+1])
}

func WindowSizeEventPush(prgrm *ast.CXProgram, width float64, height float64) {
	EventPush(prgrm, Event{eventType: AppWindowSize, horizontal: width, vertical: height})
}

func WindowPositionEventPush(prgrm *ast.CXProgram, x float64, y float64) {
	EventPush(prgrm, Event{eventType: AppWindowPosition, horizontal: x, vertical: y})
}

func FramebufferSizeEventPush(prgrm *ast.CXProgram, width float64, height float64) {
	EventPush(prgrm, Event{eventType: AppFramebufferSize, horizontal: width, vertical: height})
}

// ScrollEventPush queues the offsets of a mouse wheel or touchpad scroll.
func ScrollEventPush(prgrm *ast.CXProgram, xoff float64, yoff float64) {
	EventPush(prgrm, Event{eventType: AppScroll, horizontal: xoff, vertical: yoff})
}

func KeyboardEventPush(prgrm *ast.CXProgram, action ActionType, key int32, scancode int64, mods int32) {
	EventPush(prgrm, Event{eventType: AppKeyboard, action: action, key: key, scancode: scancode, mods: mods})
}

func MouseEventPush(prgrm *ast.CXProgram, eventType EventType, action ActionType, button int32, touch int64, mods int32, x float64, y float64) {
	EventPush(prgrm, Event{eventType: eventType, action: action, key: button, scancode: touch, mods: mods, horizontal: x, vertical: y})
}

// eventsTake moves the queued events of the run to its polled ones and
// returns them.
func (state *RunState) eventsTake() []Event {
	state.CxfxEventsLock.Lock()
	defer state.CxfxEventsLock.Unlock()
	state.CxfxEventsPolled = append(state.CxfxEventsPolled[:0], state.CxfxEvents...)
	state.CxfxEvents = state.CxfxEvents[:0]
	return state.CxfxEventsPolled
}

func PollEvents(prgrm *ast.CXProgram) {
	polled := runStateOf(prgrm).eventsTake()
	for i := range polled {
		e := &polled[i]
		switch e.eventType {
		case AppStart, AppStop:
			cxfxAppCallbackCall(prgrm, e.eventType, 0)
		case AppKeyboard:
			cxfxCallbackInputsI32(prgrm, 1, e.key)
			cxfxCallbackInputsI32(prgrm, 2, int32(e.scancode))
			cxfxCallbackInputsI32(prgrm, 3, int32(e.action))
			cxfxCallbackInputsI32(prgrm, 4, e.mods)
			cxfxAppCallbackCall(prgrm, e.eventType, 4)
		case AppMouse:
			cxfxCallbackInputsI32(prgrm, 1, e.key)
			cxfxCallbackInputsI64(prgrm, 2, e.scancode)
			cxfxCallbackInputsI32(prgrm, 3, int32(e.action))
			cxfxCallbackInputsI32(prgrm, 4, e.mods)
			cxfxCallbackInputsF64(prgrm, 5, e.horizontal)
			cxfxCallbackInputsF64(prgrm, 6, e.vertical)
			cxfxAppCallbackCall(prgrm, e.eventType, 6)
		case AppFramebufferSize, AppWindowSize, AppWindowPosition:
			cxfxCallbackInputsI32(prgrm, 1, int32(e.horizontal)) // TODO : use float64 (deprecate int32)
			cxfxCallbackInputsI32(prgrm, 2, int32(e.vertical))   // TODO : use float64 (deprecate int32)
			cxfxAppCallbackCall(prgrm, e.eventType, 2)
		case AppScroll:
			cxfxCallbackInputsF64(prgrm, 1, e.horizontal)
			cxfxCallbackInputsF64(prgrm, 2, e.vertical)
			cxfxAppCallbackCall(prgrm, e.eventType, 2)
		case AppCursorPos: // TODO : to deprecate
			cxfxCallbackInputsF64(prgrm, 1, e.horizontal)
			cxfxCallbackInputsF64(prgrm, 2, e.vertical)
			cxfxAppCallbackCall(prgrm, e.eventType, 2)
		case AppMouseButton: // TODO to deprecate
			cxfxCallbackInputsI32(prgrm, 1, e.key)
			cxfxCallbackInputsI32(prgrm, 2, int32(e.action))
			cxfxCallbackInputsI32(prgrm, 3, e.mods)
			cxfxAppCallbackCall(prgrm, e.eventType, 3)
		}
	}
}
