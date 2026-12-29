package lower

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering reads the operators and
	// allocates nothing at run time, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// hostAbiCommand lowers a command of fixed size to op and its operands, which
// vm copies between the variables and the struct, see docs/IR.md. Every field
// is an i64. The outputs find their addresses before the command runs, as on
// the old loop.
func (s *state) hostAbiCommand(code []ir.Instr, cxAtomicOp *ast.CXAtomicOperator, callee *ast.CXFunction, op ir.Opcode) ([]ir.Instr, ReasonCode) {
	prgrm := s.stateProgram
	inputs := cxAtomicOp.InputsGet(prgrm)
	outputs := cxAtomicOp.OutputsGet(prgrm)
	calleeOutputCount := len(callee.OutputsGet(prgrm))
	if len(inputs) != len(callee.InputsGet(prgrm)) || len(outputs) > calleeOutputCount {
		return code, ReasonOperandCount
	}
	operands := make([]ir.Instr, 0, len(inputs)+len(outputs))
	for i, signatureIndex := range inputs {
		if ast.CXTypeSignaturePassBy(prgrm, prgrm.CXTypeSignatureFromArrayGet(signatureIndex)) == opcodetable.PassByReference {
			return code, ReasonOperandByReference
		}
		var input operand
		var reason ReasonCode
		if code, input, reason = s.read(code, signatureIndex); reason != ReasonNone {
			return code, reason
		}
		if input.operandSizeBytes != hostabi.CommandFieldSizeBytes {
			return code, ReasonOperandCount
		}
		in := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: hostAbiFieldOffset(i), InstrN: hostabi.CommandFieldSizeBytes}
		operandSet(prgrm, &in, 0, input)
		operands = append(operands, in)
	}
	// From the first output that needs a store on, every output goes through
	// scratch, so the outputs reach the variables in order.
	var stores []ir.Instr
	for i, signatureIndex := range outputs {
		lowered, output, store, reason := s.writeBegin(code, signatureIndex, hostabi.CommandFieldSizeBytes)
		if code = lowered; reason != ReasonNone {
			return code, reason
		}
		switch {
		case store.pendingStoreActive:
			stores = append(stores, store.pendingStoreInstr)
		case len(stores) > 0:
			move := ir.Instr{InstrOpcode: ir.OpcodeMove, InstrN: hostabi.CommandFieldSizeBytes}
			operandSet(prgrm, &move, 2, output)
			output = operand{operandOffset: s.scratch(hostabi.CommandFieldSizeBytes), operandSizeBytes: hostabi.CommandFieldSizeBytes}
			operandSet(prgrm, &move, 0, output)
			stores = append(stores, move)
		}
		in := ir.Instr{InstrOpcode: ir.OpcodeCallResult, InstrA: hostAbiFieldOffset(len(inputs) + i), InstrN: hostabi.CommandFieldSizeBytes}
		if i == calleeOutputCount-1 {
			in.InstrA = hostabi.CommandErrorOffset
		}
		operandSet(prgrm, &in, 2, output)
		operands = append(operands, in)
	}
	code = append(code, ir.Instr{InstrOpcode: op, InstrN: uint32(len(operands))})
	return append(append(code, operands...), stores...), ReasonNone
}

// hostAbiFieldOffset returns the offset of field index in its struct.
func hostAbiFieldOffset(index int) uint32 {
	return uint32(hostabi.CommandHeaderSizeBytes + hostabi.CommandFieldSizeBytes*index)
}

// hostAbiCommandFixedSize reports whether op is a command that hostAbiCommand lowers.
// A command with bytes uses the block at sp.
func hostAbiCommandFixedSize(op ir.Opcode) bool {
	return ir.OpcodeHostAbi(op) && !ir.OpcodeHostAbiCommandType(op).CommandTypeVariable()
}
