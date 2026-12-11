package ir

// Func is one function. FuncCode is fixed once the image is built and ends
// with OpcodeReturn. A function that was not lowered has no code. Its lines
// are ImageLines[FuncLineFirst : FuncLineFirst+FuncLineCount], in pc order,
// and its variables ImageLocals[FuncLocalFirst : FuncLocalFirst+FuncLocalCount],
// by offset.
type Func struct {
	FuncCode           []Instr
	FuncFrameSizeBytes uint32
	FuncInputs         []Slot
	FuncOutputs        []Slot
	FuncLineFirst      uint32
	FuncLineCount      uint32
	FuncLocalFirst     uint32
	FuncLocalCount     uint32
}
