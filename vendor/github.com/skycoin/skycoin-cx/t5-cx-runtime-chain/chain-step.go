package chain

import (
	"crypto/sha256"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Genesis and apply run the old
	// loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-interpreter"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
)

// Step is one step of a chain, genesis or a call: the hash of the
// state it starts from, the state it ends with and the hash of that state.
// Genesis starts from the compiled program before it runs. StepStepCount
// is the steps the run took, see chainStepLimitSet.
type Step struct {
	StepPreviousHash [sha256.Size]byte
	StepState        []byte
	StepHash         [sha256.Size]byte
	StepStepCount    uint64
}

// StepGenesis runs *init and main of the compiled prgrm once and returns
// the first state. The memory sizes of the run must be those of spec, see
// SpecMemoryApply.
func StepGenesis(prgrm *ast.CXProgram, spec Spec) (Step, *Refusal) {
	var step Step
	if problem := SpecCheck(spec); problem != nil {
		return step, problem
	}
	if problem := modeRefusal(prgrm, spec); problem != nil {
		return step, problem
	}
	if problem := recursionRefusal(prgrm); problem != nil {
		return step, problem
	}
	modeLibrariesClear(prgrm)
	if problem := chainMemoryCheck(prgrm, spec); problem != nil {
		return step, problem
	}
	prgrm.CxIrState.CxIrStateMngGrowBoundary()
	prgrm.CxIrState.StringPool.StringPoolFreeze()
	compiled, err := ast.CXProgramSerialize(prgrm, true, nil)
	if err != nil {
		return step, refusalNew(RefusalCodeState, "the compiled program does not serialize: %v", err)
	}
	step.StepPreviousHash = StateHash(compiled)
	modeRandomSeed(prgrm, step.StepPreviousHash)
	interpreter.RunPrepare(prgrm)
	chainStepLimitSet(prgrm, spec)
	defer chainStepLimitSet(prgrm, Spec{})
	err = interpreter.RunCompiled(prgrm, 0, nil)
	step.StepStepCount = prgrm.ProgramStepCount
	if err != nil {
		return step, refusalNew(RefusalCodeRun, "genesis: %v", err)
	}
	if problem := chainRunCheck(prgrm, "genesis"); problem != nil {
		return step, problem
	}
	return chainStepFinish(prgrm, step)
}

// StepApply loads state, runs call on it and returns the next state. The
// call runs a function already in the state, and no code is added.
func StepApply(state []byte, spec Spec, call Call) (Step, *Refusal) {
	step := Step{StepPreviousHash: StateHash(state)}
	if problem := SpecCheck(spec); problem != nil {
		return step, problem
	}
	SpecMemoryApply(spec)
	prgrm, err := ast.Deserialize(state, nil)
	if err != nil {
		return step, refusalNew(RefusalCodeState, "the state does not load: %v", err)
	}
	defer ast.ProgramMemoryRelease(prgrm)
	printer.CompileErrorsRegister(prgrm)
	if problem := chainMemoryCheck(prgrm, spec); problem != nil {
		return step, problem
	}
	if problem := modeRefusal(prgrm, spec); problem != nil {
		return step, problem
	}
	if problem := recursionRefusal(prgrm); problem != nil {
		return step, problem
	}
	modeLibrariesClear(prgrm)
	modeRandomSeed(prgrm, step.StepPreviousHash)
	prgrm.CxIrState.CxIrStateMngGrowBoundary()
	prgrm.CxIrState.StringPool.StringPoolFreeze()
	fn, problem := chainCallFunction(prgrm, spec, call)
	if problem != nil {
		return step, problem
	}
	interpreter.RunPrepare(prgrm)
	inputs, problem := chainCallInputs(prgrm, fn, call)
	if problem != nil {
		return step, problem
	}
	chainStepLimitSet(prgrm, spec)
	err = interpreter.RunFunctionCall(prgrm, prgrm.CXProgramFunctionGid(fn), inputs)
	step.StepStepCount = prgrm.ProgramStepCount
	if err != nil {
		return step, refusalNew(RefusalCodeRun, "call %s: %v", call.CallFunction, err)
	}
	if problem := chainRunCheck(prgrm, "call "+stepDescriptionText(call.CallFunction)); problem != nil {
		return step, problem
	}
	return chainStepFinish(prgrm, step)
}
