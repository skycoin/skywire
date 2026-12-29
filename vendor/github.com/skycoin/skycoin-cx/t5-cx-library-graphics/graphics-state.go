//go:build cxfx

// VIOLATION HOST-131: G, pins memory of CX for the graphics processor. It moves to cx-host.

package graphics

import (
	"runtime"
)

// State holds what GLFW and GL have once for the process, see #432. RunState
// holds what belongs to one run.
type State struct {
	// CxfxTextBuffer is the scratch a GL name is copied into with a NUL.
	CxfxTextBuffer []byte

	// CxfxShaderSource holds the arguments of glShaderSource. It is on the
	// heap, since cgo rejects a pointer to a global that holds a pointer, and
	// CxfxShaderSourcePinner pins program memory while GL reads the source.
	CxfxShaderSource       *ShaderSourceArgument
	CxfxShaderSourcePinner runtime.Pinner

	// CxfxGlfwInitialized is set once glfw.Init has run.
	CxfxGlfwInitialized bool
}
