package vm

import (
	"time"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// timeSleepRun runs the wait command for time.Sleep, with its i32 milliseconds
// at A. A negative time is 0, as on the old loop.
func (machine *Machine) timeSleepRun(state *hostabi.ProgramState, in *ir.Instr) Stop {
	milliseconds := rI32(machine.MachineMemory, in.InstrA+machine.MachineFramePointer&-uint32(in.InstrMode&ir.InstrModeFrameA))
	command, _ := state.ProgramStateCommandTake(hostabi.CommandTypeClockMonotonicNanosecondsWait, 0)
	command.CommandFieldSet(hostabi.ClockMonotonicNanosecondsWaitWaitNanosecondsOffset, int64(max(0, milliseconds))*int64(time.Millisecond))
	if !state.ProgramStateCommandRun(command, machine.MachineMemory) {
		return machine.slowStop(StopHostAbiEnded)
	}
	return machine.clockWaitStop(state)
}

// clockWaitRun runs the wait command, with its operands after it, and stops
// with StopTimeWait while the host still waits. A replay goes on at once.
func (machine *Machine) clockWaitRun(state *hostabi.ProgramState, in *ir.Instr, operands []ir.Instr) Stop {
	if in.InstrM != 0 {
		return machine.timeSleepRun(state, in)
	}
	machine.machineResumePc += in.InstrN
	if stop := machine.hostAbiOperandsRun(state, hostabi.CommandTypeClockMonotonicNanosecondsWait, operands); stop != stopSlow {
		return stop
	}
	return machine.clockWaitStop(state)
}

// clockWaitStop returns StopTimeWait at the next instruction when the last
// command started a wait.
func (machine *Machine) clockWaitStop(state *hostabi.ProgramState) Stop {
	if state.ProgramStateWaitNanosecondsRead() == 0 {
		return stopSlow
	}
	machine.machineTimeWaiting = true
	return StopTimeWait
}

// clockWaitFinish waits for the rest of the wait after StopTimeWait. It
// returns false when the host stopped the run.
func (machine *Machine) clockWaitFinish() bool {
	machine.machineTimeWaiting = false
	machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeTimeWait)
	machine.MachineHostAbi.ProgramStateWaitRun()
	return !machine.MachineStopRequested.Load()
}

// MachineTimeWaitNanosecondsRead returns the rest of the wait after
// StopTimeWait, 0 when it is over.
func (machine *Machine) MachineTimeWaitNanosecondsRead() int64 {
	if !machine.machineTimeWaiting {
		return 0
	}
	return machine.MachineHostAbi.ProgramStateWaitNanosecondsRead()
}
