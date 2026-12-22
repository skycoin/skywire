//go:build cxfx && !js

package graphics

import (
	"github.com/skycoin/skycoin-cx/t0-cx-library-glfw"
)

// windowPointerIdentifier is -1, the mouse, as desktop GLFW reports no touch.
func windowPointerIdentifier(window *glfw.Window) int64 {
	return -1
}
