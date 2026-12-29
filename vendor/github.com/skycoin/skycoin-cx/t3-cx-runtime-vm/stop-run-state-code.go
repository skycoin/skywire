package vm

import "github.com/skycoin/skycoin-cx/t2-cx-core-runstate"

// stopRunStateCodes is what a run does after each Stop. StopReturn ends the
// run only when main returned. Read only.
var stopRunStateCodes = [StopCount]runstate.CxRunStateCode{
	StopReturn:                   runstate.CxRunStateCodeEndedReturn,
	StopOutputFull:               runstate.CxRunStateCodeOutputRoomWait,
	StopTestFailed:               runstate.CxRunStateCodeTestFailureReport,
	StopDivideByZero:             runstate.CxRunStateCodeEndedFault,
	StopStackOverflow:            runstate.CxRunStateCodeEndedFault,
	StopOpcodeInvalid:            runstate.CxRunStateCodeEndedOpcodeRefused,
	StopIndexNegative:            runstate.CxRunStateCodeEndedFault,
	StopIndexOutOfRange:          runstate.CxRunStateCodeEndedFault,
	StopAddressInvalid:           runstate.CxRunStateCodeEndedFault,
	StopOutputFlush:              runstate.CxRunStateCodeOutputWrittenWait,
	StopCipherHashStateInvalid:   runstate.CxRunStateCodeEndedFault,
	StopCipherHashStateTableFull: runstate.CxRunStateCodeEndedFault,
	StopNetReplayRecordMismatch:  runstate.CxRunStateCodeEndedReplayDifference,
	StopHeapExhausted:            runstate.CxRunStateCodeEndedFault,
	StopStrParseInvalid:          runstate.CxRunStateCodeEndedFault,
	StopProgramExit:              runstate.CxRunStateCodeEndedExit,
	StopProgramStopped:           runstate.CxRunStateCodeEndedStopRequest,
	StopOldLoopOperatorFault:     runstate.CxRunStateCodeEndedFault,
	StopFunctionValueNil:         runstate.CxRunStateCodeEndedFault,
	StopHostAbiEnded:             runstate.CxRunStateCodeEndedReplayDifference,
	StopTimeWait:                 runstate.CxRunStateCodeTimeWait,
}

// runStateCodeStopSet sets what the run does after stop. The run of an image
// of sys/cxir leaves the state to the program that runs it.
func (machine *Machine) runStateCodeStopSet(stop Stop) {
	if machine.machineRunStateParent {
		return
	}
	code := stopRunStateCodes[stop]
	if stop == StopReturn && machine.machineEntry != machine.MachineImage.ImageEntryMain {
		code = runstate.CxRunStateCodeInstructionsExecute
	}
	machine.MachineRunState.CxRunStateCodeSet(code)
}

// hostAbiOpcodeShownRun is hostAbiOpcodeRun for a run whose state is read.
func (machine *Machine) hostAbiOpcodeShownRun() Stop {
	previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostCommandExecute)
	stop := machine.hostAbiOpcodeRun()
	machine.MachineRunState.CxRunStateCodeSet(previous)
	return stop
}
