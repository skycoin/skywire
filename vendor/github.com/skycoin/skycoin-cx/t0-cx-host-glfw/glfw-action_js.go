package glfw

// Action is the state of a key or button, Release, Press or Repeat.
type Action int

// The actions of GLFW.
const (
	Release Action = 0
	Press   Action = 1
	Repeat  Action = 2
)
