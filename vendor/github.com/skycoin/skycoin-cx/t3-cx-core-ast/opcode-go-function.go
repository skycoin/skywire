package ast

// OpcodeGoFunction is the signature of an opcode or library function handler.
type OpcodeGoFunction func(prgrm *CXProgram, inputs []CXValue, outputs []CXValue)
