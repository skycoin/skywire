//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// Hint is the Hint of go-gl/glfw.
type Hint = goglfw.Hint
