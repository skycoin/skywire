package lower

// Failure is one function that did not lower. FailureExpression indexes its
// expressions. FailureOpcode is the language opcode for
// ReasonOpcodeOutsideSubset and 0 otherwise.
type Failure struct {
	FailureFunction   uint32
	FailureExpression uint32
	FailureReason     ReasonCode
	FailureOpcode     uint32
}
