package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// hostAbiBlockFieldSizeBytes is the size of an i64 of the block at sp.
const hostAbiBlockFieldSizeBytes = uint32(hostabi.CommandFieldSizeBytes)

// hostAbiOpcodeRun runs the command or clock opcode at MachinePc. A command of
// fixed size has its operands after it, and one with bytes uses the block at sp.
// A machine without a host, as the one of sys/cxir, does not run it.
func (machine *Machine) hostAbiOpcodeRun() Stop {
	code := machine.MachineImage.ImageFuncs[machine.MachineFunction].FuncCode
	in := &code[machine.MachinePc]
	op, offset := in.InstrOpcode, machine.MachineStackPointer
	machine.machineResumePc = machine.MachinePc + 1
	if ir.OpcodeClock(op) {
		return machine.timeRead(op, in.InstrC+machine.MachineFramePointer&-uint32(in.InstrMode&ir.InstrModeFrameC>>2))
	}
	state := machine.MachineHostAbi
	if state == nil {
		return machine.slowStop(StopOpcodeInvalid)
	}
	if op >= ir.OpcodeHostAbiFileOpenRead && op <= ir.OpcodeHostAbiFileRemove {
		if machine.fileLogOutputFlushNeeded() {
			machine.machineResumePc = machine.MachinePc
			return StopOutputFlush
		}
		machine.machineResumePc += in.InstrN
		previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostCommandExecute)
		stop := machine.hostAbiOperandsRun(state, ir.OpcodeHostAbiCommandType(op), code[machine.MachinePc+1:machine.machineResumePc])
		machine.MachineRunState.CxRunStateCodeSet(previous)
		return stop
	}
	if op == ir.OpcodeHostAbiClockMonotonicNanosecondsWait {
		return machine.clockWaitRun(state, in, code[machine.machineResumePc:machine.machineResumePc+in.InstrN])
	}
	if in.InstrM != 0 {
		return machine.randomNumberGenerate(state, in)
	}
	commandType := ir.OpcodeHostAbiCommandType(op)
	if !commandType.CommandTypeVariable() {
		machine.machineResumePc += in.InstrN
		return machine.hostAbiOperandsRun(state, commandType, code[machine.MachinePc+1:machine.machineResumePc])
	}
	if op == ir.OpcodeHostAbiStringCreate {
		return machine.hostAbiStringCreate(state, offset)
	}
	return machine.hostAbiBufferBytes(state, commandType, offset)
}

// hostAbiOperandsRun runs a command of fixed size with operands, its inputs and
// then the outputs the program takes, all i64. ImageCheck checked their offsets.
func (machine *Machine) hostAbiOperandsRun(state *hostabi.ProgramState, commandType hostabi.CommandType, operands []ir.Instr) Stop {
	memory := machine.MachineMemory
	framePointer := machine.MachineFramePointer
	command, _ := state.ProgramStateCommandTake(commandType, 0)
	for len(operands) > 0 && operands[0].InstrOpcode == ir.OpcodeCallArg {
		in := &operands[0]
		wUI64(command, in.InstrC, rUI64(memory, in.InstrA+framePointer&-uint32(in.InstrMode&ir.InstrModeFrameA)))
		operands = operands[1:]
	}
	if !state.ProgramStateCommandRun(command, memory) {
		return machine.slowStop(StopHostAbiEnded)
	}
	for i := range operands {
		in := &operands[i]
		wUI64(memory, in.InstrC+framePointer&-uint32(in.InstrMode&ir.InstrModeFrameC>>2), rUI64(command, in.InstrA))
	}
	return stopSlow
}

// hostAbiStringCreate runs string_create on the block str, string, error.
func (machine *Machine) hostAbiStringCreate(state *hostabi.ProgramState, offset uint32) Stop {
	text, valid := memoryStrRead(machine.MachineMemory, offset, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	outputs := offset + machinePointerSizeBytes
	command, taken := state.ProgramStateCommandTake(hostabi.CommandTypeStringCreate, len(text))
	if !taken {
		return machine.hostAbiRefuse(hostabi.CommandTypeStringCreate, outputs, hostabi.CommandErrorRingFull)
	}
	command.CommandFieldSet(hostabi.StringCreateByteCountOffset, int64(len(text)))
	copy(command[hostabi.StringCreateBytesOffset:], text)
	return machine.hostAbiFinish(state, command, hostAbiBlockFieldSizeBytes, outputs)
}

// hostAbiBufferBytes runs buffer_bytes_write or buffer_bytes_read on the block
// buffer, start, count, the address and size of a ui8 array, error.
func (machine *Machine) hostAbiBufferBytes(state *hostabi.ProgramState, commandType hostabi.CommandType, offset uint32) Stop {
	memory := machine.MachineMemory
	bytesOperand := offset + 3*hostAbiBlockFieldSizeBytes
	address := rPointer(memory, bytesOperand)
	sizeBytes := rPointer(memory, bytesOperand+machinePointerSizeBytes)
	outputs := bytesOperand + 2*machinePointerSizeBytes
	if address > uint64(len(memory)) || sizeBytes > uint64(len(memory))-address {
		return machine.slowStop(StopAddressInvalid)
	}
	count := valuetypes.I64Read(memory, valuetypes.Pointer(offset+2*hostAbiBlockFieldSizeBytes))
	if count < 0 || uint64(count) > sizeBytes {
		return machine.hostAbiRefuse(commandType, outputs, hostabi.CommandErrorRange)
	}
	content := memory[address : address+uint64(count)]
	command, taken := state.ProgramStateCommandTake(commandType, len(content))
	if !taken {
		return machine.hostAbiRefuse(commandType, outputs, hostabi.CommandErrorRingFull)
	}
	copy(command[hostabi.CommandHeaderSizeBytes:], memory[offset:bytesOperand])
	if commandType == hostabi.CommandTypeBufferBytesWrite {
		copy(command[hostabi.BufferBytesWriteBytesOffset:], content)
	}
	stop := machine.hostAbiFinish(state, command, bytesOperand-offset, outputs)
	if stop == stopSlow && commandType == hostabi.CommandTypeBufferBytesRead && command.CommandErrorOf() == hostabi.CommandErrorNone {
		copy(content, command[hostabi.BufferBytesReadBytesOffset:])
	}
	return stop
}

// hostAbiFinish runs command and copies its outputs, the fields after
// inputBytes, and its error to the block at outputs.
func (machine *Machine) hostAbiFinish(state *hostabi.ProgramState, command hostabi.Command, inputBytes uint32, outputs uint32) Stop {
	if !state.ProgramStateCommandRun(command, machine.MachineMemory) {
		return machine.slowStop(StopHostAbiEnded)
	}
	fieldsEnd := uint32(hostabi.CommandSizeTable[command.CommandTypeOf().CommandTypeIndex()])
	copied := copy(machine.MachineMemory[outputs:], command[hostabi.CommandHeaderSizeBytes+inputBytes:fieldsEnd])
	valuetypes.I64Write(machine.MachineMemory, valuetypes.Pointer(outputs+uint32(copied)), int64(command.CommandErrorOf()))
	state.ProgramStateCommandsReclaim()
	return stopSlow
}

// hostAbiRefuse writes 0 to the outputs of a command that did not run and
// commandError after them.
func (machine *Machine) hostAbiRefuse(commandType hostabi.CommandType, outputs uint32, commandError hostabi.CommandError) Stop {
	index := commandType.CommandTypeIndex()
	outputBytes := uint32(hostabi.CommandSizeTable[index]-hostabi.CommandHeaderSizeBytes) - uint32(hostabi.CommandInputCountTable[index])*hostAbiBlockFieldSizeBytes
	clear(machine.MachineMemory[outputs : outputs+outputBytes])
	valuetypes.I64Write(machine.MachineMemory, valuetypes.Pointer(outputs+outputBytes), int64(commandError))
	return stopSlow
}
