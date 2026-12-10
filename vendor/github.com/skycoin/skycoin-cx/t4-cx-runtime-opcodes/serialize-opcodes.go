package opcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates a byte slice,
	// which adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// OpSerialize returns what its aff value selects as a []ui8: the whole
// running program with its memory, a memory segment, a variable, or a
// package, function or struct, see "Affordances" in docs/IR.md. A variable
// of a function that is not running is the runtime error
// CXRuntimeInvalidArgument.
// GCREACH: allocates the output byte slice, which adds to the GC pressure,
// see docs/GarbageCollector.md.
// VIOLATION VMALLOC-023: runs the serializer, compiler code, #407.
func OpSerialize(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	byts, ok := ast.AffordanceSerialize(prgrm, ast.AffordanceValueRead(prgrm.Memory, inputs[0].Offset))
	if !ok {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}
	count := valuetypes.IntToPtrCast(len(byts))
	if count == 0 {
		outputs[0].PtrSet(prgrm, 0)
		return
	}
	if count > ast.SliceElementLimit(prgrm, 1) {
		ast.HeapOutOfMemory(prgrm, uint64(valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes)+uint64(count))
		return
	}
	slice := ast.SliceResizeEx(prgrm, 0, count, 1)
	if prgrm.RuntimeFaultRaised() {
		return
	}
	copy(ast.SliceElementsGet(prgrm, slice, 1), byts)
	outputs[0].PtrSet(prgrm, slice)
}

// OpDeserialize checks that a []ui8 holds a program this cx can load. Bytes
// that do not, such as those of a selection, are a runtime error. The
// program itself is not kept.
// VIOLATION VMALLOC-023: runs the serializer, compiler code, #407.
func OpDeserialize(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	byts := inputs[0].SliceUI8Get(prgrm)
	// OBJMODEL: state.CXProgramMng.CXProgramAlloc(), phase 4 #371.
	// Now a constructor call, site S1309.
	if _, err := ast.Deserialize(byts, nil); err != nil {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}
}
