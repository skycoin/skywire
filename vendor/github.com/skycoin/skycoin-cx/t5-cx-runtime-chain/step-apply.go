// Package chain runs a CX program as the state of a chain, see
// docs/Chain.md. Genesis runs the program once, and each call after it runs
// one function already in the state. The state is the canonical image of
// the program and its memory, and its hash is the sha256 of the image.
package chain

import (
	"crypto/sha256"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Genesis and apply run the old
	// loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
)

// StateHash returns the hash of state, the sha256 of the image.
func StateHash(state []byte) [sha256.Size]byte {
	return sha256.Sum256(state)
}

// chainMemoryCheck returns nil when the memory of prgrm has the sizes of
// spec, which are part of its image.
func chainMemoryCheck(prgrm *ast.CXProgram, spec Spec) *Refusal {
	if prgrm.Stack.SizeBytes != spec.SpecStackSizeBytes || ast.HeapCap(prgrm) != spec.SpecHeapMax || opcodetable.HeapSizeInit != spec.SpecHeapInitial {
		return refusalNew(RefusalCodeState, "the program has stack %d and heap cap %d, the chain spec says %d and %d", prgrm.Stack.SizeBytes, ast.HeapCap(prgrm), spec.SpecStackSizeBytes, spec.SpecHeapMax)
	}
	return nil
}

// chainRunCheck prints the runtime error or failed assert that ended the
// run of step and returns it, or nil when the run ended well.
func chainRunCheck(prgrm *ast.CXProgram, step stepDescriptionText) *Refusal {
	if prgrm.RuntimeError.RuntimeErrorRecordRaised {
		code := printer.RuntimeErrorPrint(prgrm)
		if code == valuetypes.CXRuntimeStepLimit {
			return refusalNew(RefusalCodeStepLimit, "%s reached the step limit of %d steps", step, prgrm.ProgramStepLimit)
		}
		return refusalNew(RefusalCodeRun, "%s ended with a runtime error, exit code %d", step, code)
	}
	if prgrm.ProgramAssertFailed {
		return refusalNew(RefusalCodeRun, "%s failed an assert", step)
	}
	return nil
}

// chainStepFinish writes the canonical image of prgrm after a run as the
// state of step. The stack holds no live frame between steps, so it is
// cleared, and the call stack is emptied.
func chainStepFinish(prgrm *ast.CXProgram, step Step) (Step, *Refusal) {
	clear(prgrm.Memory[prgrm.Stack.StartsAt : prgrm.Stack.StartsAt+prgrm.Stack.SizeBytes])
	prgrm.Stack.Pointer = 0
	prgrm.CallStackTop = 0
	clear(prgrm.CallStack)
	prgrm.ProgramHalted = false
	state, err := ast.CXProgramSerialize(prgrm, true, nil)
	if err != nil {
		return step, refusalNew(RefusalCodeState, "the state does not serialize: %v", err)
	}
	step.StepState = state
	step.StepHash = StateHash(state)
	return step, nil
}

// chainStepLimitSet makes the next run of prgrm count its steps from 0 and
// stop at the step_limit of spec. A step is one expression of the old loop
// that is not a line marker, see docs/Chain.md. Spec{} turns the limit off.
func chainStepLimitSet(prgrm *ast.CXProgram, spec Spec) {
	prgrm.ProgramStepLimit = spec.SpecStepLimit
	prgrm.ProgramStepCount = 0
}
