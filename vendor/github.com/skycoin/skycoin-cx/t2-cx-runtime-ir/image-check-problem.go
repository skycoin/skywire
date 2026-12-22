package ir

// ImageCheckProblem says why ImageCheck refused an image.
type ImageCheckProblem uint32

const (
	// ImageCheckProblemNone is an image vm may run.
	ImageCheckProblemNone ImageCheckProblem = iota
	// ImageCheckProblemLayout is a stack, data segment and scratch that do
	// not fit one memory of at most 4 GiB with room after the stack.
	ImageCheckProblemLayout
	// ImageCheckProblemEntry is an entry that is no function with code.
	ImageCheckProblemEntry
	// ImageCheckProblemTables is a function whose lines or variables lie
	// outside the tables of the image, or a frame larger than the stack.
	ImageCheckProblemTables
	// ImageCheckProblemOpcode is OpcodeInvalid, a number past the last
	// opcode, OpcodeOldLoopOperatorRun or OpcodeFunctionValueCall.
	ImageCheckProblemOpcode
	// ImageCheckProblemEnd is a function whose last instruction is neither
	// OpcodeReturn nor OpcodeJump, so the run could leave its code.
	ImageCheckProblemEnd
	// ImageCheckProblemJump is a jump outside its function.
	ImageCheckProblemJump
	// ImageCheckProblemCall is a call of a function that has no code, a call
	// or a library opcode without an OpcodeCallFrame before it in the same
	// block, or a frame that does not hold the callee.
	ImageCheckProblemCall
	// ImageCheckProblemOperand is an operand outside the memory or outside
	// the frame of its function.
	ImageCheckProblemOperand
	// ImageCheckProblemText is a print of bytes outside ImageText.
	ImageCheckProblemText
	// ImageCheckProblemOperation is a library opcode the image does not
	// enable in ImageOperationsEnabled (decision D119).
	ImageCheckProblemOperation
	// ImageCheckProblemSize is a function longer than the labels the caller
	// gave room for.
	ImageCheckProblemSize
	// ImageCheckProblemCount is one past the last problem.
	ImageCheckProblemCount
)
