//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// MouseButton is the MouseButton of go-gl/glfw.
type MouseButton = goglfw.MouseButton
