package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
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
	if image.ImageHeapSize == 0 {
		return
	}
	clear(machine.MachineMemory[machine.machineDataEnd : uint64(machine.machineDataEnd)+uint64(machine.MachineHeapSize)])
	heapCap := valuetypes.Pointer(image.ImageHeapSize)
	machine.MachineHeapSize = max(min(valuetypes.Pointer(image.ImageHeapSizeInit), heapCap), opcodetable.NullHeapAddressOffset)
	machine.MachineHeapPointer = opcodetable.NullHeapAddressOffset
	machine.MachineHeapPressure = 0
	machine.MachineHeapPressureLimit = machine.heapPressureLimit()
	clear(machine.MachineMemory[machine.machineDataEnd : uint64(machine.machineDataEnd)+uint64(machine.MachineHeapSize)])
}

// heapPressureLimit is heapPressureLimit of the old loop: the free heap, but
// no more than half of what is left below the heap cap.
func (machine *Machine) heapPressureLimit() valuetypes.Pointer {
	heapCap := valuetypes.Pointer(machine.MachineImage.ImageHeapSize)
	room := heapCap - min(machine.MachineHeapPointer, heapCap)
	return min(machine.MachineHeapSize-machine.MachineHeapPointer, room/2)
}

// heapResize is MemoryResize of the old loop. Growing clears the new bytes
// but those from keptFrom to keptTo, a payload written before its object
// was allocated. Nothing is kept when both are 0.
func (machine *Machine) heapResize(size valuetypes.Pointer, expand bool, keptFrom uint64, keptTo uint64) {
	size = min(size, valuetypes.Pointer(machine.MachineImage.ImageHeapSize))
	if size == machine.MachineHeapSize {
		return
	}
	if expand && size > machine.MachineHeapSize {
		start := uint64(machine.machineDataEnd)
		low, high := start+uint64(machine.MachineHeapSize), start+uint64(size)
		clear(machine.MachineMemory[low:max(low, min(high, keptFrom))])
		clear(machine.MachineMemory[max(low, min(high, keptTo)):high])
	}
	machine.MachineHeapSize = size
}

// heapAllocate is SequenceAllocate of the old loop. It returns the address
// of size new bytes, or false after it set MachineHeapRequest for
// StopHeapExhausted. The last kept bytes of the object are already written
// and growing the heap keeps them.
func (machine *Machine) heapAllocate(size valuetypes.Pointer, kept valuetypes.Pointer) (uint32, bool) {
	address := machine.MachineHeapPointer
	free := address + size
	if free > machine.MachineHeapSize {
		if free > valuetypes.Pointer(machine.MachineImage.ImageHeapSize) || free < address {
			machine.MachineHeapRequest = uint64(size)
			return 0, false
		}
		grown := max(free, valuetypes.F32ToPtrCast(float32(free)/(1.0-machine.MachineHeapFreeRatioMinimum)))
		end := uint64(machine.machineDataEnd) + uint64(free)
		machine.heapResize(grown, true, end-uint64(kept), end)
	}
	machine.MachineHeapPointer = free
	machine.MachineHeapPressure += size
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
	machine.MachineHeapPointer = machine.MachineHeapCollector(machine)
	used := machine.MachineHeapPointer
	free := 1.0 - float32(used)/float32(machine.MachineHeapSize)
	if free < machine.MachineHeapFreeRatioMinimum {
		machine.heapResize(valuetypes.F32ToPtrCast(float32(used)/(1.0-machine.MachineHeapFreeRatioMinimum)), true, 0, 0)
	}
	if free > machine.MachineHeapFreeRatioMaximum {
		size := valuetypes.F32ToPtrCast(float32(used) / (1.0 - machine.MachineHeapFreeRatioMaximum))
		if size > valuetypes.Pointer(machine.MachineImage.ImageHeapSizeInit) {
			machine.heapResize(size, false, 0, 0)
		}
	}
	machine.MachineHeapPressure = 0
	machine.MachineHeapPressureLimit = machine.heapPressureLimit()
}

// heapObjectValid reports whether the object at address and size bytes of
// it lie in the heap.
func (machine *Machine) heapObjectValid(heapObjectAddress uint64, size uint64) bool {
	return heapObjectAddress >= uint64(machine.machineDataEnd) && heapObjectAddress+size <= uint64(machine.machineHeapEnd)
}

// sliceLength is SliceLenGet of the old loop for the slice pointer object,
// 0 for a nil slice. It returns false for a pointer outside the heap.
func (machine *Machine) sliceLength(heapObjectAddress uint64) (uint64, bool) {
	if heapObjectAddress == 0 || heapObjectAddress == uint64(valuetypes.InvalidPointer) {
		return 0, true
	}
	if !machine.heapObjectValid(heapObjectAddress, uint64(valuetypes.ObjectHeaderSize+opcodetable.SliceHeaderSize)) {
		return 0, false
	}
	return rPointer(machine.MachineMemory, uint32(heapObjectAddress)+uint32(valuetypes.ObjectHeaderSize+valuetypes.PointerSize)), true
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
	length, valid := machine.sliceLength(heapObjectAddress)
	if !valid {
		return machine.slowStop(StopAddressInvalid)
	}
	if uint64(index) >= length {
		return machine.slowStop(StopIndexOutOfRange)
	}
	wUI32(mem, c, uint32(heapObjectAddress)+uint32(valuetypes.ObjectHeaderSize+opcodetable.SliceHeaderSize)+uint32(index)*n)
	return stopSlow
}

// sliceCapacityGrow is sliceCapacityGrow of the old loop: the capacity
// doubles up to at least length elements. A slice too large for the heap
// cap is StopHeapExhausted.
func (machine *Machine) sliceCapacityGrow(capacity valuetypes.Pointer, length valuetypes.Pointer, elementSize valuetypes.Pointer) (valuetypes.Pointer, bool) {
	var limit valuetypes.Pointer
	if heapCap := valuetypes.Pointer(machine.MachineImage.ImageHeapSize); heapCap > valuetypes.ObjectHeaderSize+opcodetable.SliceHeaderSize {
		limit = heapCap - valuetypes.ObjectHeaderSize - opcodetable.SliceHeaderSize
	}
	if elementSize > 1 {
		limit /= elementSize
	}
	if length > limit {
		machine.MachineHeapRequest = uint64(valuetypes.ObjectHeaderSize+opcodetable.SliceHeaderSize) + uint64(length)*uint64(elementSize)
		return 0, false
	}
	grown := limit
	if capacity <= limit/2 {
		grown = capacity * 2
	}
	return max(grown, length), true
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

// sliceAppendBytes appends count elements of elementSize bytes to the slice
// object input and returns the object of the result, as
// sliceAppend does.
func (machine *Machine) sliceAppendBytes(input uint64, elementSize uint32, count uint32, elements []byte) (uint32, Stop) {
	mem := machine.MachineMemory
	const header = uint32(valuetypes.ObjectHeaderSize)
	inputLength, valid := machine.sliceLength(input)
	if !valid {
		return 0, machine.slowStop(StopAddressInvalid)
	}
	var capacity valuetypes.Pointer
	if input != 0 && input != uint64(valuetypes.InvalidPointer) {
		capacity = valuetypes.Pointer(rPointer(mem, uint32(input)+header))
	}
	length := valuetypes.Pointer(inputLength) + valuetypes.Pointer(count)
	output := uint32(input)
	if length > capacity {
		grown, fits := machine.sliceCapacityGrow(capacity, length, valuetypes.Pointer(elementSize))
		if !fits {
			return 0, machine.slowStop(StopHeapExhausted)
		}
		size := valuetypes.ObjectHeaderSize + opcodetable.SliceHeaderSize + grown*valuetypes.Pointer(elementSize)
		heapObjectAddress, allocated := machine.heapAllocate(size, 0)
		if !allocated {
			return 0, machine.slowStop(StopHeapExhausted)
		}
		valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), size)
		wPointer(mem, heapObjectAddress+header, uint32(grown))
		output = heapObjectAddress
	}
	wPointer(mem, output+header+machinePointerSize, uint32(length))
	at := output + header + uint32(opcodetable.SliceHeaderSize)
	if uint64(output) != input && inputLength > 0 {
		from := uint32(input) + header + uint32(opcodetable.SliceHeaderSize)
		copy(mem[at:at+uint32(inputLength)*elementSize], mem[from:])
	}
	at += uint32(inputLength) * elementSize
	copy(mem[at:at+uint32(len(elements))], elements)
	return output, stopSlow
}

// strAllocate writes a new str object holding text, as StrAllocate.
func (machine *Machine) strAllocate(text []byte) (uint32, Stop) {
	size := valuetypes.ObjectHeaderSize + valuetypes.IntToPtrCast(len(text))
	heapObjectAddress, allocated := machine.heapAllocate(size, 0)
	if !allocated {
		return 0, machine.slowStop(StopHeapExhausted)
	}
	valuetypes.ObjectSizeWrite(machine.MachineMemory, valuetypes.Pointer(heapObjectAddress), size)
	copy(machine.MachineMemory[heapObjectAddress+uint32(valuetypes.ObjectHeaderSize):heapObjectAddress+uint32(size)], text)
	return heapObjectAddress, stopSlow
}

// escapedAllocate runs OpcodeHeapEscapedAllocate as EscapedAllocate: a new
// object of n payload bytes, header and payload zeroed, whose pointer goes to
// slot.
func (machine *Machine) escapedAllocate(slot uint32, n uint32) Stop {
	mem := machine.MachineMemory
	size := valuetypes.ObjectHeaderSize + valuetypes.Pointer(n)
	heapObjectAddress, allocated := machine.heapAllocate(size, 0)
	if !allocated {
		return machine.slowStop(StopHeapExhausted)
	}
	clear(mem[heapObjectAddress : heapObjectAddress+uint32(size)])
	valuetypes.ObjectSizeWrite(mem, valuetypes.Pointer(heapObjectAddress), size)
	wPointer(mem, slot, heapObjectAddress)
	return stopSlow
}

// stringLength is StrSizeRead of the old loop for the str at address.
func (machine *Machine) stringLength(address uint32) (int32, bool) {
	heapObjectAddress := rPointer(machine.MachineMemory, address)
	if heapObjectAddress == 0 || heapObjectAddress == uint64(valuetypes.InvalidPointer) {
		return 0, true
	}
	if heapObjectAddress < uint64(machine.MachineImage.ImageDataStart) || heapObjectAddress+uint64(valuetypes.ObjectHeaderSize) > uint64(machine.machineHeapEnd) {
		return 0, false
	}
	size := valuetypes.ObjectSizeRead(machine.MachineMemory, valuetypes.Pointer(heapObjectAddress)) - valuetypes.ObjectHeaderSize
	return int32(size), true
}
