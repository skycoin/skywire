//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// Window is the Window of go-gl/glfw.
type Window = goglfw.Window
