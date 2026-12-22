//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// Key is the Key of go-gl/glfw.
type Key = goglfw.Key
