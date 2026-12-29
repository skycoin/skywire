package ast

import "github.com/skycoin/skycoin-cx/t2-cx-core-runstate"

// ProgramTimeWaitRun waits for the time that the last clock command named. A
// caller that set ProgramTimeWaitReturns gets the run back in place of it.
func (prgrm *CXProgram) ProgramTimeWaitRun() {
	state := prgrm.ProgramHostAbi
	if state == nil || prgrm.RuntimeFaultRaised() || state.ProgramStateWaitNanosecondsRead() == 0 {
		return
	}
	if prgrm.ProgramTimeWaitReturns && prgrm.ProgramCallbackDepth == 0 {
		prgrm.ProgramTimeWaiting = true
		prgrm.ProgramHalted = true
		return
	}
	prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeTimeWait)
	state.ProgramStateWaitRun()
	// The command is done, so its opcode does not go back to host-command-execute.
	prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeInstructionsExecute)
}
