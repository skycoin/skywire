package vm

import (
	"strconv"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// The str opcodes that allocate, see docs/IR.md "Strings". A str is a
// pointer to an object whose payload is its bytes, as in the old loop.

// strConcatenate runs OpcodeStrConcatenation as StrConcatSet: a new object
// holding the str at a and then the str at b, whose pointer goes to c.
func (machine *Machine) strConcatenate(a uint32, b uint32, c uint32) Stop {
	mem := machine.MachineMemory
	first, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	second, valid := memoryStrRead(mem, b, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.IntToPtrCast(len(first)+len(second))
	heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, 0)
	if !allocated {
		return machine.slowStop(StopHeapExhausted)
	}
	valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
	payload := mem[heapObjectAddress+uint32(valuetypes.ObjectHeaderSizeBytes) : heapObjectAddress+uint32(objectSizeBytes)]
	copy(payload[copy(payload, first):], second)
	wPointer(mem, c, heapObjectAddress)
	return stopSlow
}

// formatAppend writes text after the bytes sprintf formatted so far. They
// lie where the payload of the next heap object goes, so OpcodeStrOfFormat
// allocates the str around them without a copy. Bytes past the heap cap
// are counted and not written, and that allocation then fails.
func (machine *Machine) formatAppend(text []byte) {
	at := uint64(machine.machineDataEnd) + uint64(machine.MachineHeapPointer) + uint64(valuetypes.ObjectHeaderSizeBytes) + uint64(machine.machineFormatSizeBytes)
	if at+uint64(len(text)) <= uint64(machine.machineHeapEnd) {
		copy(machine.MachineMemory[at:], text)
	}
	machine.machineFormatSizeBytes += uint32(len(text))
}

// strOfFormat runs OpcodeStrOfFormat as sprintf runs StrBytesSet: the
// formatted bytes become a new str whose pointer goes to c.
func (machine *Machine) strOfFormat(c uint32) Stop {
	formatSizeBytes := machine.machineFormatSizeBytes
	machine.machineFormatSizeBytes = 0
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.Pointer(formatSizeBytes)
	heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, valuetypes.Pointer(formatSizeBytes))
	if !allocated {
		return machine.slowStop(StopHeapExhausted)
	}
	valuetypes.ObjectSizeWrite(machine.MachineMemory, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
	wPointer(machine.MachineMemory, c, heapObjectAddress)
	return stopSlow
}

// sliceOfStr runs OpcodeSliceOfStr as OpStrBytesOfString: a new []ui8 of
// capacity and length the size of the str at a, whose pointer goes to c. An
// empty str gives a nil slice and allocates nothing.
func (machine *Machine) sliceOfStr(a uint32, c uint32) Stop {
	mem := machine.MachineMemory
	strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	if len(strText) == 0 {
		wPointer(mem, c, 0)
		return stopSlow
	}
	count, fits := machine.sliceCapacityGrow(0, valuetypes.IntToPtrCast(len(strText)), 1)
	if !fits {
		return machine.slowStop(StopHeapExhausted)
	}
	const header = uint32(valuetypes.ObjectHeaderSizeBytes)
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes + count
	heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, 0)
	if !allocated {
		return machine.slowStop(StopHeapExhausted)
	}
	valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
	wPointer(mem, heapObjectAddress+header, uint32(count))
	wPointer(mem, heapObjectAddress+header+machinePointerSizeBytes, uint32(count))
	copy(mem[heapObjectAddress+header+uint32(opcodetable.SliceHeaderSizeBytes):], strText)
	wPointer(mem, c, heapObjectAddress)
	return stopSlow
}

// formatSubstr runs OpcodeFormatSubstr: bytes i32 b to i32 c of the str at a
// go to the format buffer, after the range check of OpStrSubstr.
func (machine *Machine) formatSubstr(a uint32, b uint32, c uint32) Stop {
	mem := machine.MachineMemory
	strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	begin, end := rI32(mem, b), rI32(mem, c)
	if begin < 0 || end < begin || int(end) > len(strText) {
		return machine.slowStop(StopIndexOutOfRange)
	}
	machine.formatAppend(strText[begin:end])
	return stopSlow
}

// strParse runs OpcodeStrParseI32, OpcodeStrParseI64 and OpcodeStrParseF64 as
// OpStrToI32, OpStrToI64 and OpStrToF64: the number the str at a holds goes
// to c, and text that is not one is StopStrParseInvalid.
func (machine *Machine) strParse(op ir.Opcode, a uint32, c uint32) Stop {
	mem := machine.MachineMemory
	strText, valid := memoryStrRead(mem, a, machine.machineHeapEnd)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	parsed := false
	switch op {
	case ir.OpcodeStrParseI32:
		var parsedInt int64
		if parsedInt, parsed = valuetypes.DecimalParseInt(strText, 32); parsed {
			wI32(mem, c, int32(parsedInt))
		}
	case ir.OpcodeStrParseI64:
		var parsedInt int64
		if parsedInt, parsed = valuetypes.DecimalParseInt(strText, 64); parsed {
			wI64(mem, c, parsedInt)
		}
	default:
		// VIOLATION STRHOT-577: B, strconv.ParseFloat takes a string, a view of the program bytes, #412.
		parsedFloat, err := strconv.ParseFloat(unsafe.String(unsafe.SliceData(strText), len(strText)), 64)
		if parsed = err == nil; parsed {
			wF64(mem, c, parsedFloat)
		}
	}
	if !parsed {
		return machine.slowStop(StopStrParseInvalid)
	}
	return stopSlow
}
