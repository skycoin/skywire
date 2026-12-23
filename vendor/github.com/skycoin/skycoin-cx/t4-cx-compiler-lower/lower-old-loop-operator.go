package lower

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering reads the operators and
	// allocates nothing at run time, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// oldLoopOperatorRunnable reports whether the built-in opcode, which has no vm
// form, runs on vm through OpcodeOldLoopOperatorRun: a registered function
// without a vm form, or an operator of the file, graphics, random or clock
// library.
// Each touches only its operands, the heap through SequenceAllocate and state
// of its own library, so it runs the same on the memory of vm. The heap of
// the old loop must start where the heap of the image does.
func (s *state) oldLoopOperatorRunnable(opcode int) bool {
	heapStart := s.stateProgram.Data.StartsAt + s.stateProgram.Data.SizeBytes
	if !s.stateOldLoopOperatorsAllowed || s.stateProgram.Heap.StartsAt != heapStart {
		return false
	}
	if function := ast.ExtensionFunctionOf(opcode); function != nil {
		return function.ExtensionFunctionVmRun == nil
	}
	if libraryOpcodeOf(opcode) != ir.OpcodeInvalid || opcode > 0 && opcode < opcodeTableCount && s.stateTable[opcode].opcodeEntryOpcode != ir.OpcodeInvalid {
		return false
	}
	switch opcodetable.OpcodeLibraryOf(opcode) {
	case opcodetable.LibraryCodeFile, opcodetable.LibraryCodeGraphics, opcodetable.LibraryCodeRandom, opcodetable.LibraryCodeClock:
		return true
	}
	return false
}

// oldLoopOperatorRun lowers the current atomic operator to
// OpcodeOldLoopOperatorRun. The operator may allocate, so the heap ticks after
// it as after any opcode that allocates.
func (s *state) oldLoopOperatorRun(code []ir.Instr) []ir.Instr {
	s.stateHeapUsed = true
	return append(code, ir.Instr{InstrOpcode: ir.OpcodeOldLoopOperatorRun, InstrN: uint32(s.stateAtomicOperatorIndex), InstrM: uint32(s.stateExpressionIndex)}, ir.Instr{InstrOpcode: ir.OpcodeHeapCollect})
}
