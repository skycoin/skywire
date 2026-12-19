package ast

// OpcodeDispatchFunction runs the opcode code on its operands and reports
// false for an opcode this binary does not link.
type OpcodeDispatchFunction func(prgrm *CXProgram, code int, inputs []CXValue, outputs []CXValue) bool
