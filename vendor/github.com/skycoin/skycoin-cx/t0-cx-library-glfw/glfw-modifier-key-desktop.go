//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// ModifierKey is the ModifierKey of go-gl/glfw.
type ModifierKey = goglfw.ModifierKey
