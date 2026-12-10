package vm

import (
	"time"

	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// The host opcodes and the program arguments, see docs/IR.md "Host calls".

// timeRead runs OpcodeTimeUnixNano and OpcodeTimeUnixMilli as OpTimeUnixNano
// and OpTimeUnixMilli read the clock.
func (machine *Machine) timeRead(op ir.Opcode, c uint32) {
	now := time.Now().UnixNano()
	if op == ir.OpcodeTimeUnixMilli {
		now /= int64(time.Millisecond)
	}
	wI64(machine.MachineMemory, c, now)
}

// ArgumentsWrite gives os.Args at MachineArgumentsAddress the
// MachineArguments, as osArgsWrite of the old loop does after *init and
// before main: a new str for each argument appended to a slice that starts
// nil. A program without os.Args has the address 0 and gets nothing.
func (machine *Machine) ArgumentsWrite() Stop {
	if machine.MachineArgumentsAddress == 0 {
		return StopReturn
	}
	var slice uint32
	var element [8]byte
	for _, argument := range machine.MachineArguments {
		heapObjectAddress, stop := machine.strAllocate(argument)
		if stop != stopSlow {
			return stop
		}
		wPointer(element[:], 0, heapObjectAddress)
		if slice, stop = machine.sliceAppendBytes(uint64(slice), machinePointerSizeBytes, 1, element[:machinePointerSizeBytes]); stop != stopSlow {
			return stop
		}
	}
	wPointer(machine.MachineMemory, machine.MachineArgumentsAddress, slice)
	return StopReturn
}

// osprocRun runs OpcodeOsprocRun on the block at offset, the inputs command
// str, maxSize i32, timeoutMs i32 and dir str, then the outputs runError
// i32, exitCode i32 and output str, as OpOsprocRun.
func (machine *Machine) osprocRun(offset uint32) Stop {
	if machine.MachineProgramRun == nil {
		return machine.slowStop(StopOpcodeInvalid)
	}
	mem := machine.MachineMemory
	pointer := machinePointerSizeBytes
	command, valid := memoryStrRead(mem, offset, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	directory, valid := memoryStrRead(mem, offset+pointer+8, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	runError, exitCode, output := machine.MachineProgramRun(command, rI32(mem, offset+pointer), rI32(mem, offset+pointer+4), directory)
	outputs := offset + 2*pointer + 8
	wI32(mem, outputs, runError)
	wI32(mem, outputs+4, exitCode)
	heapObjectAddress, stop := machine.strAllocate(output)
	if stop != stopSlow {
		return stop
	}
	wPointer(mem, outputs+8, heapObjectAddress)
	return stopSlow
}
