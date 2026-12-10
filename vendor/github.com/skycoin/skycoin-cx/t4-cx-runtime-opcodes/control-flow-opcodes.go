package opcodes

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file reads and writes values
	// and allocates nothing, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

func OpIdentity(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var out1 *ast.CXArgument
	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1302.
		out1 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))

		var elt *ast.CXArgument
		if len(out1.Fields) > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1303.
			elt = prgrm.CXArgFromArrayGet(out1.Fields[len(out1.Fields)-1])
		} else {
			elt = out1
		}

		if ast.CXArgumentStringSlicePointer(elt) {
			if ast.CXTypeSignaturePassBy(prgrm, inputs[0].TypeSignature) == opcodetable.PassByReference {
				outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
			} else {
				outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
			}
		} else if ast.CXArgumentTakesAddress(prgrm, elt, inputs[0].TypeSignature) {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		} else {
			// Pass by value
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		}
	} else if outputs[0].TypeSignature.Type == ast.TypeAtomic {
		if outputs[0].TypeSignature.PassBy == opcodetable.PassByReference {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		} else {
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		}
	} else if outputs[0].TypeSignature.Type == ast.TypePointerAtomic {
		if ast.CXTypeSignaturePointerValue(prgrm, inputs[0].TypeSignature) {
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		} else {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		}
	} else if outputs[0].TypeSignature.Type == ast.TypeArrayAtomic {
		outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
	} else if outputs[0].TypeSignature.Type == ast.TypePointerArrayAtomic || outputs[0].TypeSignature.Type == ast.TypePointerSliceAtomic {
		if inputs[0].TypeSignature.PassBy == opcodetable.PassByReference {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		} else {
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		}
	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		if outputs[0].TypeSignature.PassBy == opcodetable.PassByReference {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		} else {
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		}
	} else if outputs[0].TypeSignature.Type == ast.TypeStruct || outputs[0].TypeSignature.Type == ast.TypePointerStruct {
		if ast.CXTypeSignatureStructTakesAddress(prgrm, outputs[0].TypeSignature, inputs[0].TypeSignature) {
			outputs[0].PtrSet(prgrm, ast.PointerOfAddress(prgrm, inputs[0].Offset))
		} else {
			outputs[0].BytesSet(prgrm, inputs[0].BytesGet(prgrm))
		}
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}
}

func OpGoto(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	call := prgrm.CurrentCallGet()
	expr := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(call.Function).Expressions[call.ExpressionIndex]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1304.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	call.ExpressionIndex = call.ExpressionIndex + cxAtomicOp.ThenDelta
}

func OpJmp(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	call := prgrm.CurrentCallGet()
	expr := inputs[0].Expression

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1305.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	if inputs[0].BoolGet(prgrm) {
		call.ExpressionIndex = call.ExpressionIndex + cxAtomicOp.ThenDelta
	} else {
		call.ExpressionIndex = call.ExpressionIndex + cxAtomicOp.ElseDelta
	}
}

func OpAbsJmp(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	call := prgrm.CurrentCallGet()
	expr := inputs[0].Expression

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1306.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	if inputs[0].BoolGet(prgrm) {
		call.ExpressionIndex = cxAtomicOp.ThenDelta
	} else {
		call.ExpressionIndex = cxAtomicOp.ElseDelta
	}
}

func OpBreak(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	call := prgrm.CurrentCallGet()
	expr := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(call.Function).Expressions[call.ExpressionIndex]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1307.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	call.ExpressionIndex = call.ExpressionIndex + cxAtomicOp.ThenDelta
}

func OpContinue(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	call := prgrm.CurrentCallGet()
	expr := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(call.Function).Expressions[call.ExpressionIndex]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1308.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	call.ExpressionIndex = call.ExpressionIndex + cxAtomicOp.ThenDelta
}

func OpNop(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	// No Operation
	// Do Nothing
}

func OpPtrEq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, inputs[0].PtrGet(prgrm) == inputs[1].PtrGet(prgrm))
}

func OpPtrUneq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, inputs[0].PtrGet(prgrm) != inputs[1].PtrGet(prgrm))
}
