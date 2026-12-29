package ast

import hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"

// ProgramHostNumberRead runs a host ABI command without inputs and returns its
// one output, for the old clock and rand opcodes. It raises a runtime error
// and returns 0 when the run has no host or the host ended the program.
func (prgrm *CXProgram) ProgramHostNumberRead(commandType hostabi.CommandType) int64 {
	state := prgrm.ProgramHostAbi
	if state == nil {
		RuntimeFaultRaise(prgrm, RuntimeHostMissing{})
		return 0
	}
	command, taken := state.ProgramStateCommandTake(commandType, 0)
	if !taken || !state.ProgramStateCommandRun(command, prgrm.Memory) {
		RuntimeFaultRaise(prgrm, hostabi.CommandHostEnded{})
		return 0
	}
	output := command.CommandField(hostabi.CommandHeaderSizeBytes)
	state.ProgramStateCommandsReclaim()
	return output
}
