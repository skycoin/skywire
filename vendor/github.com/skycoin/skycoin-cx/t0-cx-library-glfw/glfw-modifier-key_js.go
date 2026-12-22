package glfw

// ModifierKey is the set of modifier keys held, the bits of GLFW.
type ModifierKey int

// The modifier bits of GLFW.
const (
	ModifierKeyShift   ModifierKey = 0x0001
	ModifierKeyControl ModifierKey = 0x0002
	ModifierKeyAlt     ModifierKey = 0x0004
	ModifierKeySuper   ModifierKey = 0x0008
)
