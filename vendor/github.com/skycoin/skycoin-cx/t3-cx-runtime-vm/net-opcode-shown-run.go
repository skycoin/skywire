package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// netOpcodeShownRun is netOpcodeRun with the state of the run around it. A
// net.Update with a time limit waits for the network, and the opcodes that
// only read what it took are short commands.
func (machine *Machine) netOpcodeShownRun(op ir.Opcode, offset uint32) bool {
	code := runstate.CxRunStateCodeHostCommandExecute
	switch op {
	case ir.OpcodeNetUpdate:
		if valuetypes.I32Read(machine.MachineMemory, valuetypes.Pointer(offset)) != 0 {
			code = runstate.CxRunStateCodeHostAnswerWait
		}
	case ir.OpcodeNetReadyCount, ir.OpcodeNetReadyNext, ir.OpcodeNetClock:
		if !machine.MachineRunState.CxRunStateShortCommandsShown() {
			return netOpcodeRun(machine.MachineNet, op, machine.MachineMemory, offset)
		}
	}
	previous := machine.MachineRunState.CxRunStateCodeSet(code)
	ran := netOpcodeRun(machine.MachineNet, op, machine.MachineMemory, offset)
	machine.MachineRunState.CxRunStateCodeSet(previous)
	return ran
}
