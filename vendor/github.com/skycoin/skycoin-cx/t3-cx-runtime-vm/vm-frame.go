package vm

// Frame is a caller saved by a call. FramePc is where it continues.
type Frame struct {
	FrameFunction uint32
	FramePc       uint32
	FramePointer  uint32
}
