//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// Action is the Action of go-gl/glfw.
type Action = goglfw.Action
