package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// The heap of a machine is the old loop's heap at the same addresses: it
// starts at the end of the data segment, allocates by bumping
// MachineHeapPointer, grows and shrinks by the same ratios and collects at
// the same expressions, so a run leaves the same bytes in the stack, the
// data segment and the heap. See docs/GarbageCollector.md "The vm".

// HeapCollector collects the heap of machine and returns the new heap
// pointer. The host builds the roots from the frames of machine as the old
// loop builds them from its call stack, MachineFrames[:MachineDepth] and
// then MachineFunction at MachineFramePointer.
type HeapCollector func(machine *Machine) valuetypes.Pointer

// heapReset gives the heap its first size and clears the bytes the last run
// used. Bytes above the heap size are cleared when the heap grows into them.
func (machine *Machine) heapReset() {
	image := machine.MachineImage
	if image.ImageHeapSizeBytes == 0 {
		return
	}
	clear(machine.MachineMemory[machine.machineDataEnd : uint64(machine.machineDataEnd)+uint64(machine.MachineHeapSizeBytes)])
	heapCap := valuetypes.Pointer(image.ImageHeapSizeBytes)
	machine.MachineHeapSizeBytes = max(min(valuetypes.Pointer(image.ImageHeapSizeInit), heapCap), opcodetable.NullHeapAddressOffset)
	machine.MachineHeapPointer = opcodetable.NullHeapAddressOffset
	machine.MachineHeapPressure = 0
	machine.MachineHeapPressureLimit = machine.heapPressureLimit()
	clear(machine.MachineMemory[machine.machineDataEnd : uint64(machine.machineDataEnd)+uint64(machine.MachineHeapSizeBytes)])
}

// heapPressureLimit is heapPressureLimit of the old loop: the free heap, but
// no more than half of what is left below the heap cap.
func (machine *Machine) heapPressureLimit() valuetypes.Pointer {
	heapCap := valuetypes.Pointer(machine.MachineImage.ImageHeapSizeBytes)
	room := heapCap - min(machine.MachineHeapPointer, heapCap)
	return min(machine.MachineHeapSizeBytes-machine.MachineHeapPointer, room/2)
}

// heapResize is MemoryResize of the old loop. Growing clears the new bytes
// but those from keptFrom to keptTo, a payload written before its object
// was allocated. Nothing is kept when both are 0.
func (machine *Machine) heapResize(heapSizeBytes valuetypes.Pointer, expand bool, keptFrom uint64, keptTo uint64) {
	heapSizeBytes = min(heapSizeBytes, valuetypes.Pointer(machine.MachineImage.ImageHeapSizeBytes))
	if heapSizeBytes == machine.MachineHeapSizeBytes {
		return
	}
	if expand && heapSizeBytes > machine.MachineHeapSizeBytes {
		start := uint64(machine.machineDataEnd)
		low, high := start+uint64(machine.MachineHeapSizeBytes), start+uint64(heapSizeBytes)
		clear(machine.MachineMemory[low:max(low, min(high, keptFrom))])
		clear(machine.MachineMemory[max(low, min(high, keptTo)):high])
	}
	machine.MachineHeapSizeBytes = heapSizeBytes
}

// heapAllocate is SequenceAllocate of the old loop. It returns the address
// of sizeBytes new bytes, or false after it set MachineHeapRequest for
// StopHeapExhausted. The last kept bytes of the object are already written
// and growing the heap keeps them.
func (machine *Machine) heapAllocate(sizeBytes valuetypes.Pointer, kept valuetypes.Pointer) (uint32, bool) {
	address := machine.MachineHeapPointer
	free := address + sizeBytes
	if free > machine.MachineHeapSizeBytes {
		if free > valuetypes.Pointer(machine.MachineImage.ImageHeapSizeBytes) || free < address {
			machine.MachineHeapRequest = uint64(sizeBytes)
			return 0, false
		}
		grown := max(free, valuetypes.F32ToPtrCast(float32(free)/(1.0-machine.MachineHeapFreeRatioMinimum)))
		end := uint64(machine.machineDataEnd) + uint64(free)
		machine.heapResize(grown, true, end-uint64(kept), end)
	}
	machine.MachineHeapPointer = free
	machine.MachineHeapPressure += sizeBytes
	return uint32(address) + machine.machineDataEnd, true
}

// heapCollect is the tick of the old loop after an expression that
// allocates: past the pressure limit it collects, then keeps
// MinHeapFreeRatio to MaxHeapFreeRatio of the heap free, as
// GarbageCollectorTrigger does. Without a collector the heap only grows.
func (machine *Machine) heapCollect() {
	if machine.MachineHeapPressure <= machine.MachineHeapPressureLimit || machine.MachineHeapCollector == nil {
		return
	}
	previous := machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHeapCollect)
	machine.MachineHeapPointer = machine.MachineHeapCollector(machine)
	used := machine.MachineHeapPointer
	free := 1.0 - float32(used)/float32(machine.MachineHeapSizeBytes)
	if free < machine.MachineHeapFreeRatioMinimum {
		machine.heapResize(valuetypes.F32ToPtrCast(float32(used)/(1.0-machine.MachineHeapFreeRatioMinimum)), true, 0, 0)
	}
	if free > machine.MachineHeapFreeRatioMaximum {
		heapSizeBytes := valuetypes.F32ToPtrCast(float32(used) / (1.0 - machine.MachineHeapFreeRatioMaximum))
		if heapSizeBytes > valuetypes.Pointer(machine.MachineImage.ImageHeapSizeInit) {
			machine.heapResize(heapSizeBytes, false, 0, 0)
		}
	}
	machine.MachineHeapPressure = 0
	machine.MachineHeapPressureLimit = machine.heapPressureLimit()
	machine.MachineRunState.CxRunStateCodeSet(previous)
}

// heapObjectValid reports whether the object at address and sizeBytes bytes of
// it lie in the heap.
func (machine *Machine) heapObjectValid(heapObjectAddress uint64, sizeBytes uint64) bool {
	return heapObjectAddress >= uint64(machine.machineDataEnd) && heapObjectAddress+sizeBytes <= uint64(machine.machineHeapEnd)
}

// sliceLength is SliceLenGet of the old loop for the slice pointer object,
// 0 for a nil slice. It returns false for a pointer outside the heap.
func (machine *Machine) sliceLength(heapObjectAddress uint64) (uint64, bool) {
	if heapObjectAddress == 0 || heapObjectAddress == uint64(valuetypes.InvalidPointer) {
		return 0, true
	}
	if !machine.heapObjectValid(heapObjectAddress, uint64(valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes)) {
		return 0, false
	}
	return rPointer(machine.MachineMemory, uint32(heapObjectAddress)+uint32(valuetypes.ObjectHeaderSizeBytes+valuetypes.PointerSizeBytes)), true
}

// sliceIndex writes to c the address of element i32 b of the slice whose
// pointer is at slot, n bytes per element, as finalOffsetSliceIndexes.
func (machine *Machine) sliceIndex(slot uint32, b uint32, c uint32, n uint32) Stop {
	mem := machine.MachineMemory
	heapObjectAddress := rPointer(mem, slot)
	index := rI32(mem, b)
	if index < 0 {
		return machine.slowStop(StopIndexNegative)
	}
	elementCount, valid := machine.sliceLength(heapObjectAddress)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	if uint64(index) >= elementCount {
		return machine.slowStop(StopIndexOutOfRange)
	}
	wUI32(mem, c, uint32(heapObjectAddress)+uint32(valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes)+uint32(index)*n)
	return stopSlow
}

// sliceCapacityGrow is sliceCapacityGrow of the old loop: the capacity
// doubles up to at least requiredElementCount elements. A slice too large for the heap
// cap is StopHeapExhausted.
func (machine *Machine) sliceCapacityGrow(capacity valuetypes.Pointer, requiredElementCount valuetypes.Pointer, elementSizeBytes valuetypes.Pointer) (valuetypes.Pointer, bool) {
	var limit valuetypes.Pointer
	if heapCap := valuetypes.Pointer(machine.MachineImage.ImageHeapSizeBytes); heapCap > valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes {
		limit = heapCap - valuetypes.ObjectHeaderSizeBytes - opcodetable.SliceHeaderSizeBytes
	}
	if elementSizeBytes > 1 {
		limit /= elementSizeBytes
	}
	if requiredElementCount > limit {
		machine.MachineHeapRequest = uint64(valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes) + uint64(requiredElementCount)*uint64(elementSizeBytes)
		return 0, false
	}
	grown := limit
	if capacity <= limit/2 {
		grown = capacity * 2
	}
	return max(grown, requiredElementCount), true
}

// sliceAppend runs OpcodeSliceAppend as OpSliceAppend, SliceAppendResize and
// SliceResizeEx do: a slice without room for the new elements moves to a
// new object of twice the capacity, which gets the old elements.
func (machine *Machine) sliceAppend(in *ir.Instr, a uint32, b uint32, c uint32) Stop {
	mem := machine.MachineMemory
	output, stop := machine.sliceAppendBytes(rPointer(mem, a), in.InstrN, in.InstrM, mem[b:b+in.InstrM*in.InstrN])
	if stop != stopSlow {
		return stop
	}
	wPointer(mem, c, output)
	return stopSlow
}

// sliceAppendBytes appends count elements of elementSizeBytes bytes to the slice
// object input and returns the object of the result, as
// sliceAppend does.
func (machine *Machine) sliceAppendBytes(input uint64, elementSizeBytes uint32, count uint32, elements []byte) (uint32, Stop) {
	mem := machine.MachineMemory
	const header = uint32(valuetypes.ObjectHeaderSizeBytes)
	inputElementCount, valid := machine.sliceLength(input)
	if !valid {
		return 0, machine.slowStop(StopAddressInvalid)
	}
	var capacity valuetypes.Pointer
	if input != 0 && input != uint64(valuetypes.InvalidPointer) {
		capacity = valuetypes.Pointer(rPointer(mem, uint32(input)+header))
	}
	outputElementCount := valuetypes.Pointer(inputElementCount) + valuetypes.Pointer(count)
	output := uint32(input)
	if outputElementCount > capacity {
		grown, fits := machine.sliceCapacityGrow(capacity, outputElementCount, valuetypes.Pointer(elementSizeBytes))
		if !fits {
			return 0, machine.slowStop(StopHeapExhausted)
		}
		objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes + grown*valuetypes.Pointer(elementSizeBytes)
		heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, 0)
		if !allocated {
			return 0, machine.slowStop(StopHeapExhausted)
		}
		valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
		wPointer(mem, heapObjectAddress+header, uint32(grown))
		output = heapObjectAddress
	}
	wPointer(mem, output+header+machinePointerSizeBytes, uint32(outputElementCount))
	at := output + header + uint32(opcodetable.SliceHeaderSizeBytes)
	if uint64(output) != input && inputElementCount > 0 {
		from := uint32(input) + header + uint32(opcodetable.SliceHeaderSizeBytes)
		copy(mem[at:at+uint32(inputElementCount)*elementSizeBytes], mem[from:])
	}
	at += uint32(inputElementCount) * elementSizeBytes
	copy(mem[at:at+uint32(len(elements))], elements)
	return output, stopSlow
}

// strAllocate writes a new str object holding text, as StrAllocate.
func (machine *Machine) strAllocate(text []byte) (uint32, Stop) {
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.IntToPtrCast(len(text))
	heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, 0)
	if !allocated {
		return 0, machine.slowStop(StopHeapExhausted)
	}
	valuetypes.ObjectSizeWrite(machine.MachineMemory, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
	copy(machine.MachineMemory[heapObjectAddress+uint32(valuetypes.ObjectHeaderSizeBytes):heapObjectAddress+uint32(objectSizeBytes)], text)
	return heapObjectAddress, stopSlow
}

// escapedAllocate runs OpcodeHeapEscapedAllocate as EscapedAllocate: a new
// object of n payload bytes, header and payload zeroed, whose pointer goes to
// slot.
func (machine *Machine) escapedAllocate(slot uint32, n uint32) Stop {
	mem := machine.MachineMemory
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.Pointer(n)
	heapObjectAddress, allocated := machine.heapAllocate(objectSizeBytes, 0)
	if !allocated {
		return machine.slowStop(StopHeapExhausted)
	}
	clear(mem[heapObjectAddress : heapObjectAddress+uint32(objectSizeBytes)])
	valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), objectSizeBytes)
	wPointer(mem, slot, heapObjectAddress)
	return stopSlow
}

// stringLength is StrSizeRead of the old loop for the str at address.
func (machine *Machine) stringLength(address uint32) (int32, bool) {
	heapObjectAddress := rPointer(machine.MachineMemory, address)
	if heapObjectAddress == 0 || heapObjectAddress == uint64(valuetypes.InvalidPointer) {
		return 0, true
	}
	if heapObjectAddress < uint64(machine.MachineImage.ImageDataStart) || heapObjectAddress+uint64(valuetypes.ObjectHeaderSizeBytes) > uint64(machine.machineHeapEnd) {
		return 0, false
	}
	textSizeBytes := valuetypes.ObjectSizeRead(machine.MachineMemory, valuetypes.Pointer(heapObjectAddress)) - valuetypes.ObjectHeaderSizeBytes
	return int32(textSizeBytes), true
}
