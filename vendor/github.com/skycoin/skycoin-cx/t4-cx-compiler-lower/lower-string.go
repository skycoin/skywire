package lower

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering emits the vm heap
	// opcodes and allocates nothing, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// strConcatenation lowers string.Concatenation, a new str on the heap.
func (s *state) strConcatenation(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 2 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeStrConcatenation}
	for i, signatureIndex := range inputs {
		var inputOperand operand
		var reason ReasonCode
		if code, inputOperand, reason = s.read(code, signatureIndex); reason != ReasonNone {
			return code, reason
		}
		operandSet(s.stateProgram, &in, i, inputOperand)
	}
	return s.strWrite(code, in, outputs[0], nil)
}

// sprintf lowers a sprintf whose format is a str literal as printf, writing
// to the format buffer, which then becomes a new str on the heap.
func (s *state) sprintf(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) == 0 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	code, steps, values, reason := s.printfValues(code, inputs)
	if reason != ReasonNone {
		return code, reason
	}
	return s.strWrite(code, ir.Instr{InstrOpcode: ir.OpcodeStrOfFormat}, outputs[0], func(code []ir.Instr) []ir.Instr {
		return s.printfEmit(code, steps, values, true)
	})
}

// strWrite appends in, which writes a new str to its output C, and the
// collection that follows an allocation. The output address is computed
// before the instructions of before, as the old loop computes it before
// it runs the opcode.
func (s *state) strWrite(code []ir.Instr, in ir.Instr, output ast.CXTypeSignatureIndex, before func([]ir.Instr) []ir.Instr) ([]ir.Instr, ReasonCode) {
	code, destination, store, reason := s.writeBegin(code, output, machinePointerSizeBytes)
	if reason != ReasonNone {
		return code, reason
	}
	if before != nil {
		code = before(code)
	}
	operandSet(s.stateProgram, &in, 2, destination)
	s.stateHeapUsed = true
	return append(writeEnd(append(code, in), store), ir.Instr{InstrOpcode: ir.OpcodeHeapCollect}), ReasonNone
}

// strSubstring lowers string.SubstringByByteRange: the range goes to the
// format buffer after its check, then becomes a new str as in sprintf.
func (s *state) strSubstring(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 3 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeFormatSubstr}
	for i, signatureIndex := range inputs {
		var inputOperand operand
		var reason ReasonCode
		if code, inputOperand, reason = s.read(code, signatureIndex); reason != ReasonNone {
			return code, reason
		}
		operandSet(s.stateProgram, &in, i, inputOperand)
	}
	return s.strWrite(code, ir.Instr{InstrOpcode: ir.OpcodeStrOfFormat}, outputs[0], func(code []ir.Instr) []ir.Instr {
		return append(code, in)
	})
}

// strOfInteger lowers i32.str and i64.str, the decimal text of an integer of
// type typ formatted as sprintf %d formats it.
func (s *state) strOfInteger(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex, typ valuetypes.Code) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 1 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	code, inputOperand, reason := s.read(code, inputs[0])
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeFormatValue, InstrM: uint32(typ), InstrN: 'd'}
	operandSet(s.stateProgram, &in, 0, inputOperand)
	return s.strWrite(code, ir.Instr{InstrOpcode: ir.OpcodeStrOfFormat}, outputs[0], func(code []ir.Instr) []ir.Instr {
		return append(code, in)
	})
}

// sliceOfStr lowers string.BytesOfString, a new []ui8 on the heap.
func (s *state) sliceOfStr(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 1 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	code, inputOperand, reason := s.read(code, inputs[0])
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeSliceOfStr}
	operandSet(s.stateProgram, &in, 0, inputOperand)
	return s.strWrite(code, in, outputs[0], nil)
}
