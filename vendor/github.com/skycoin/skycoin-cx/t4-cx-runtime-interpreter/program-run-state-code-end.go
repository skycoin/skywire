package interpreter

import (
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file reads how a run
	// ended and allocates nothing, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// programRunStateCodeEnd returns what the run of cxprogram does after
// RunCompiled returned with err.
func programRunStateCodeEnd(cxprogram *ast.CXProgram, err error) runstate.CxRunStateCode {
	switch {
	case err != nil:
		return runstate.CxRunStateCodeEndedFault
	case cxprogram.ProgramExitCalled:
		return runstate.CxRunStateCodeEndedExit
	case cxprogram.ProgramStopped:
		return runstate.CxRunStateCodeEndedStopRequest
	case cxprogram.ProgramTimeWaiting:
		return runstate.CxRunStateCodeTimeWait
	case cxprogram.RuntimeError.RuntimeErrorRecordRaised:
		return cxprogram.RuntimeErrorRunStateCode()
	case cxprogram.CallStack[0].Function != ast.CXFunctionGidNil:
		return runstate.CxRunStateCodeTurnWait
	}
	return runstate.CxRunStateCodeEndedReturn
}
