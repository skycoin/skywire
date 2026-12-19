package ir

// InstrMode holds one bit per operand. A set bit makes the operand relative
// to the frame pointer, a clear bit makes it an absolute address.
type InstrMode uint16

const (
	InstrModeFrameA InstrMode = 1 << 0
	InstrModeFrameB InstrMode = 1 << 1
	InstrModeFrameC InstrMode = 1 << 2
	InstrModeFrameD InstrMode = 1 << 3
)
