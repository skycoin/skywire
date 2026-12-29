//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// InputMode is the InputMode of go-gl/glfw.
type InputMode = goglfw.InputMode
