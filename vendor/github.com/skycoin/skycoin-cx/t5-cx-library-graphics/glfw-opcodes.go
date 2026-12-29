//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t0-cx-host-glfw"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// A window is an i32 handle into RunState.CxfxWindowTable, returned by
// glfw.CreateWindow, see #432.

func OpGlfwFullscreen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	window := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm))
	monitor := glfw.GetPrimaryMonitor()
	mode := monitor.GetVideoMode()
	if inputs[1].BoolGet(prgrm) {
		window.SetMonitor(monitor, 0, 0, mode.Width, mode.Height, mode.RefreshRate)
	} else {
		window.SetMonitor(nil, int(inputs[2].I32Get(prgrm)), int(inputs[3].I32Get(prgrm)), int(inputs[4].I32Get(prgrm)), int(inputs[5].I32Get(prgrm)), mode.RefreshRate)
	}
	window.MakeContextCurrent()
}

func OpGlfwInit(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	glfw.Init()
	cxfxState.CxfxGlfwInitialized = true
}

func OpGlfwGetCursorPos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	x, y := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).GetCursorPos()
	outputs[0].F64Set(prgrm, x)
	outputs[1].F64Set(prgrm, y)
}

// VIOLATION STRHOT-170: B, hands the window title to GLFW, #432.
func OpGlfwCreateWindow(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	window, err := glfw.CreateWindow(int(inputs[0].I32Get(prgrm)), int(inputs[1].I32Get(prgrm)),
		stringpool.StringView(ast.ProgramStringBytesRead(prgrm, &inputs[2])), nil, nil)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}
	outputs[0].I32Set(prgrm, cxfxWindowAdd(prgrm, window))
}

func OpGlfwGetWindowContentScale(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	xscale, yscale := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).GetContentScale()
	outputs[0].F32Set(prgrm, xscale)
	outputs[1].F32Set(prgrm, yscale)
}

func OpGlfwGetMonitorContentScale(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	xscale, yscale := glfw.GetPrimaryMonitor().GetContentScale()
	outputs[0].F32Set(prgrm, xscale)
	outputs[1].F32Set(prgrm, yscale)
}

func OpGlfwGetFramebufferSize(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	width, height := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).GetFramebufferSize()
	outputs[0].I32Set(prgrm, int32(width))
	outputs[1].I32Set(prgrm, int32(height))
}

func OpGlfwGetWindowPos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	x, y := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).GetPos()
	outputs[0].I32Set(prgrm, int32(x))
	outputs[1].I32Set(prgrm, int32(y))
}

func OpGlfwGetWindowSize(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	width, height := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).GetSize()
	outputs[0].I32Set(prgrm, int32(width))
	outputs[1].I32Set(prgrm, int32(height))
}

func OpGlfwPollEvents(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if cxfxState.CxfxGlfwInitialized {
		glfw.PollEvents()
	}
	PollEvents(prgrm)
}

func glfwSetKeyCallback(prgrm *ast.CXProgram, window *glfw.Window) {
	window.SetKeyCallback(func(w *glfw.Window, key glfw.Key, scancode int, action glfw.Action, mods glfw.ModifierKey) {
		KeyboardEventPush(prgrm, ActionType(action), int32(key), int64(scancode), int32(mods))
	})
}

func glfwSetCursorPosCallback(prgrm *ast.CXProgram, window *glfw.Window, eventType EventType) {
	window.SetCursorPosCallback(func(w *glfw.Window, xpos float64, ypos float64) {
		MouseEventPush(prgrm, eventType, ActionMove, 0, windowPointerIdentifier(w), 0, xpos, ypos)
	})
}

func glfwSetMouseButtonCallback(prgrm *ast.CXProgram, window *glfw.Window, eventType EventType) {
	window.SetMouseButtonCallback(func(w *glfw.Window, key glfw.MouseButton, action glfw.Action, mods glfw.ModifierKey) {
		x, y := w.GetCursorPos()
		MouseEventPush(prgrm, eventType, ActionType(action), int32(key), windowPointerIdentifier(w), int32(mods), x, y)
	})
}

func OpGlfwSetKeyCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) { // TODO : to deprecate
	glfwSetKeyCallback(prgrm, cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)))
	cxfxAppCallbackSet(prgrm, AppKeyboard, inputs)
}

func OpGlfwSetCursorPosCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) { // TODO : to deprecate
	glfwSetCursorPosCallback(prgrm, cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)), AppCursorPos)
	cxfxAppCallbackSet(prgrm, AppCursorPos, inputs)
}

func OpGlfwSetMouseButtonCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) { // TODO : to deprecate
	glfwSetMouseButtonCallback(prgrm, cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)), AppMouseButton)
	cxfxAppCallbackSet(prgrm, AppMouseButton, inputs)
}

func OpGlfwSetKeyboardCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	glfwSetKeyCallback(prgrm, cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)))
	cxfxAppCallbackSet(prgrm, AppKeyboard, inputs)
}

func OpGlfwSetMouseCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	window := cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm))
	glfwSetCursorPosCallback(prgrm, window, AppMouse)
	glfwSetMouseButtonCallback(prgrm, window, AppMouse)
	cxfxAppCallbackSet(prgrm, AppMouse, inputs)
}

func OpGlfwSetFramebufferSizeCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).SetFramebufferSizeCallback(func(w *glfw.Window, width int, height int) {
		FramebufferSizeEventPush(prgrm, float64(width), float64(height)) // TODO : to deprecate, use float64
	})
	cxfxAppCallbackSet(prgrm, AppFramebufferSize, inputs)
}

func OpGlfwSetWindowSizeCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).SetSizeCallback(func(w *glfw.Window, width int, height int) {
		WindowSizeEventPush(prgrm, float64(width), float64(height)) // TODO : to deprecate, use float64
	})
	cxfxAppCallbackSet(prgrm, AppWindowSize, inputs)
}

func OpGlfwSetWindowPosCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).SetPosCallback(func(w *glfw.Window, x int, y int) {
		WindowPositionEventPush(prgrm, float64(x), float64(y)) // TODO to deprecate, use float64
	})
	cxfxAppCallbackSet(prgrm, AppWindowPosition, inputs)
}

func OpGlfwSetScrollCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm)).SetScrollCallback(func(w *glfw.Window, xoff float64, yoff float64) {
		ScrollEventPush(prgrm, xoff, yoff)
	})
	cxfxAppCallbackSet(prgrm, AppScroll, inputs)
}

func OpGlfwSetStartCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm))
	cxfxAppCallbackSet(prgrm, AppStart, inputs)
	EventPush(prgrm, Event{eventType: AppStart})
}

func OpGlfwSetStopCallback(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxfxWindowGet(prgrm, inputs[0].I32Get(prgrm))
	cxfxAppCallbackSet(prgrm, AppStop, inputs)
}
