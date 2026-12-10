package llvm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// OpcodeOperationName is the part of a scalar opcode name after the dot,
// such as add or the target type of a conversion.
type OpcodeOperationName string

// OpcodeTemplateText is the inline LLVM IR of a scalar opcode with its
// placeholders, such as {r} = add {T} {a}, {b}.
type OpcodeTemplateText string

// OpcodeFact is what the LLVM target knows of a scalar image opcode, taken
// from its row of constants.OpcodeDefinitionTable by t2-cx-core-opcodegen.
// OpcodeFactOperation is the part of the name after the dot, the target
// type of a conversion. OpcodeFactResult is types.UNDEFINED for no output.
// OpcodeFactTemplate is the inline LLVM IR of the opcode, from llvmTemplate
// in t2-cx-core-opcodegen, and "" for an opcode that calls its runtime
// function (decision D10).
type OpcodeFact struct {
	OpcodeFactName      opcodetable.CXBuiltinName
	OpcodeFactOperation OpcodeOperationName
	OpcodeFactType      valuetypes.Code
	OpcodeFactInputs    uint8
	OpcodeFactResult    valuetypes.Code
	OpcodeFactTemplate  OpcodeTemplateText
}

// OpcodeFactOf returns the fact of op, with an empty name for an opcode that
// is not scalar.
func OpcodeFactOf(op ir.Opcode) OpcodeFact {
	if op >= ir.OpcodeCount {
		return OpcodeFact{}
	}
	return opcodeFacts[op]
}
