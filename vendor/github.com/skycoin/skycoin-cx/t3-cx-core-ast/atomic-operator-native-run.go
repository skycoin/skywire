package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// AtomicOperatorNativeRun runs the native operator of the atomic operator at
// atomicOperatorIndex with its frame at framePointer, the step of the old
// loop, for OpcodeOldLoopOperatorRun of vm. The operands get no expression,
// which only the jump opcodes read. A runtime error or a panic is left in
// prgrm.RuntimeError, as RunCxAst leaves it.
func AtomicOperatorNativeRun(prgrm *CXProgram, atomicOperatorIndex int, framePointer valuetypes.Pointer) {
	defer RuntimeError(prgrm)
	cxAtomicOp, err := prgrm.CXAtomicOpGet(atomicOperatorIndex)
	if err != nil {
		RuntimeFaultRaise(prgrm, err)
		return
	}
	callee := prgrm.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)
	if callee == nil || !callee.BuiltIn() {
		RuntimeFaultRaise(prgrm, RuntimeOpcodeUnlinked(0))
		return
	}
	if err := stepNativeRun(prgrm, nil, cxAtomicOp, callee, &prgrm.ProgramInputValues, &prgrm.ProgramOutputValues, framePointer); err != nil {
		RuntimeFaultRaise(prgrm, err)
	}
}
