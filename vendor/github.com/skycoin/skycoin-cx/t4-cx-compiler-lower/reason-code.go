package lower

// ReasonCode says why a function did not lower.
type ReasonCode uint32

const (
	ReasonNone ReasonCode = iota
	// ReasonOpcodeOutsideSubset is a built-in outside the subset,
	// FailureOpcode names it.
	ReasonOpcodeOutsideSubset
	// ReasonOperandNotScalar is an operand of a type signature the lowering
	// does not know.
	ReasonOperandNotScalar
	// ReasonOperandIndexed is an index, field or dereference the lowering
	// does not follow, for example more indexes than array dimensions.
	ReasonOperandIndexed
	// ReasonOperandOutsideData is an absolute operand outside the data
	// segment.
	ReasonOperandOutsideData
	// ReasonOperandByReference is a reference to an inner element through a
	// pointer, which the old loop moves back by the object header.
	ReasonOperandByReference
	// ReasonOperandCount is an operator with an unexpected operand count.
	ReasonOperandCount
	// ReasonDeclarationType is a declaration of a type the old loop panics on.
	ReasonDeclarationType
	// ReasonExpressionType is an expression that is neither an atomic
	// operator nor a line.
	ReasonExpressionType
	// ReasonCalleeLayout is a call to a function whose inputs or outputs are
	// not plain frame variables.
	ReasonCalleeLayout
	// ReasonParameterLayout is a function whose own inputs or outputs are
	// not plain frame variables.
	ReasonParameterLayout
	// ReasonOperandHeap is an operand whose address goes through a slice or
	// an escaped local, which live on the heap.
	ReasonOperandHeap
	// ReasonPrintfFormat is a printf whose format is not a str literal, or a
	// verb and value the machine does not print as buildString does.
	ReasonPrintfFormat
	// ReasonOperandOutsideFrame is a stack operand that does not fit the frame
	// of its function.
	ReasonOperandOutsideFrame
	// ReasonLibraryFunctionOutsideSubset is a call through LibraryCall, osproc.Run
	// of the osproc library, which does not run on vm.
	ReasonLibraryFunctionOutsideSubset
	// ReasonOperationRefused is a program that uses a library opcode its run
	// does not enable, FailureOpcode names it. Nothing is lowered (D119).
	ReasonOperationRefused
	// ReasonFunctionValueCallImage is f(x) for a function value f in a program
	// lowered for an image file, which does not hold function values
	// (skycoin-cx#895).
	ReasonFunctionValueCallImage
	// ReasonCount is one past the last reason.
	ReasonCount
)
