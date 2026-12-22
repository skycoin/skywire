package glfw

import (
	"syscall/js"
)

// Monitor is the screen of the page.
type Monitor struct{}

// GetPrimaryMonitor returns the screen of the page.
func GetPrimaryMonitor() *Monitor { return &Monitor{} }

// GetVideoMode returns the size of the screen, at 60 frames a second.
func (monitor *Monitor) GetVideoMode() *VideoMode {
	screen := js.Global().Get("screen")
	if screen.IsUndefined() {
		return &VideoMode{Width: 0, Height: 0, RefreshRate: 60}
	}
	return &VideoMode{Width: screen.Get("width").Int(), Height: screen.Get("height").Int(), RefreshRate: 60}
}

// GetContentScale returns 1, 1. A canvas is drawn at one pixel per CSS
// pixel.
func (monitor *Monitor) GetContentScale() (float32, float32) { return 1, 1 }
