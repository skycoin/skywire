//go:build cxfx && !js

package glfw

import (
	goglfw "github.com/go-gl/glfw/v3.3/glfw"
)

// Init is glfw.Init of go-gl/glfw.
func Init() error { return goglfw.Init() }

// CreateWindow is glfw.CreateWindow of go-gl/glfw.
// VIOLATION STRHOT-377: B, hands the window title to GLFW, #432.
func CreateWindow(width, height int, title string, monitor *goglfw.Monitor, share *Window) (*Window, error) {
	return goglfw.CreateWindow(width, height, title, monitor, share)
}

// PollEvents is glfw.PollEvents of go-gl/glfw.
func PollEvents() { goglfw.PollEvents() }

// GetPrimaryMonitor is glfw.GetPrimaryMonitor of go-gl/glfw.
func GetPrimaryMonitor() *goglfw.Monitor { return goglfw.GetPrimaryMonitor() }

// WindowHint is glfw.WindowHint of go-gl/glfw.
func WindowHint(target Hint, hint int) { goglfw.WindowHint(target, hint) }

// GetTime is glfw.GetTime of go-gl/glfw.
func GetTime() float64 { return goglfw.GetTime() }

// SwapInterval is glfw.SwapInterval of go-gl/glfw.
func SwapInterval(intervalFrames int) { goglfw.SwapInterval(intervalFrames) }
