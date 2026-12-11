//go:build cxfx

package graphics

const (
	ActionRelease ActionType = 0 // TODO : break from glfw.Action
	ActionPress              = 1
	ActionRepeat             = 2
	ActionMove               = 3
)

type ActionType uint32
