package ast

import (
	"time"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// ProgramTimeSleep waits with the command clock-monotonic_nanoseconds-wait, for
// the old opcode time.Sleep. It raises a runtime error when the run has no host.
func (prgrm *CXProgram) ProgramTimeSleep(milliseconds int32) {
	state := prgrm.ProgramHostAbi
	if state == nil {
		RuntimeFaultRaise(prgrm, RuntimeHostMissing{})
		return
	}
	command, taken := state.ProgramStateCommandTake(hostabi.CommandTypeClockMonotonicNanosecondsWait, 0)
	if taken {
		// time.Sleep takes a negative time as 0.
		command.CommandFieldSet(hostabi.ClockMonotonicNanosecondsWaitWaitNanosecondsOffset, int64(max(0, milliseconds))*int64(time.Millisecond))
	}
	if !taken || !state.ProgramStateCommandRun(command, prgrm.Memory) {
		RuntimeFaultRaise(prgrm, hostabi.CommandHostEnded{})
		return
	}
	state.ProgramStateCommandsReclaim()
	prgrm.ProgramTimeWaitRun()
}
