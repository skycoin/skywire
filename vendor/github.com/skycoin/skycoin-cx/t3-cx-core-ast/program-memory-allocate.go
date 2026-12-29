package ast

import (
	"sync"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	gc "github.com/skycoin/skycoin-cx/t2-cx-core-gc"
)

// MinHeapSize is the initial heap of a program with the heap cap
// HeapSizeMaxBytes, see MinHeapSizeOf.
func MinHeapSize() valuetypes.Pointer {
	return MinHeapSizeOf(opcodetable.HeapSizeMaxBytes)
}

// MinHeapSizeOf is the initial heap of a program with the heap cap heapCap:
// HeapSizeInit, at most heapCap and at least NullHeapAddressOffset,
// the bytes of nil.
func MinHeapSizeOf(heapCap valuetypes.Pointer) valuetypes.Pointer {
	return max(min(opcodetable.HeapSizeInit, heapCap), opcodetable.NullHeapAddressOffset)
}

// HeapCap returns the heap cap of prgrm, Heap.Max, or HeapSizeMaxBytes for a
// program that has none.
func HeapCap(prgrm *CXProgram) valuetypes.Pointer {
	if prgrm.Heap.Max == 0 {
		return opcodetable.HeapSizeMaxBytes
	}
	return prgrm.Heap.Max
}

// EnsureMinimumHeapSize sizes the memory of `prgrm` before a run. It
// allocates the memory for the heap cap once, with the scratch and root
// table of the collector (D42), gives the heap `MinHeapSizeOf` bytes after
// the data segment, and starts the GC pressure from 0. It allocates nothing
// for a program it has sized.
// GCREACH: sets the GC pressure and its limit and prepares the collector,
// see docs/GarbageCollector.md.
func (cxprogram *CXProgram) EnsureMinimumHeapSize() {
	if cxprogram.Memory == nil {
		assert.RunInvariantTrue(&cxprogram.CxIrState.CxIrStateRunInvariant, false, "ast: the memory of the program was released")
	}
	heap := &cxprogram.Heap
	heap.Max = min(HeapCap(cxprogram), opcodetable.EscapeOffsetFlag/2)
	heapMemoryReserve(cxprogram)
	heapSizeBytes := valuetypes.IntToPtrCast(len(cxprogram.Memory)) - heap.StartsAt
	if heapSizeMinBytes := max(min(cxprogram.ProgramHeapInitialSizeOf(), heap.Max), opcodetable.NullHeapAddressOffset); heapSizeBytes < heapSizeMinBytes {
		memorySizeBytes := len(cxprogram.Memory)
		cxprogram.Memory = cxprogram.Memory[:heap.StartsAt+heapSizeMinBytes]
		clear(cxprogram.Memory[memorySizeBytes:])
		heap.SizeBytes = heapSizeMinBytes
	}
	GarbageCollectorPrepare(cxprogram)
	heap.Pressure = 0
	heap.PressureLimit = heapPressureLimit(cxprogram)
}

// heapMemoryReserve gives prgrm.Memory the capacity of the stack, the data
// and the heap cap, which the heap grows into without allocating. It takes
// the memory a released program left in the reserve when it is big enough.
// The heap clears what it grows into, so the reserved bytes are not cleared.
func heapMemoryReserve(prgrm *CXProgram) {
	memoryCapacityBytes := max(prgrm.Heap.StartsAt+HeapCap(prgrm), valuetypes.IntToPtrCast(len(prgrm.Memory)))
	if valuetypes.IntToPtrCast(cap(prgrm.Memory)) < memoryCapacityBytes {
		memory := memoryReserveTake(prgrm, memoryCapacityBytes)
		if memory == nil {
			memory = make([]byte, 0, memoryCapacityBytes)
		}
		prgrm.Memory = append(memory, prgrm.Memory...)
	}
}

// memoryReserve is the memory and the collector scratch of the last program
// that ProgramMemoryRelease released, kept for the next program to prepare
// (D106).
type memoryReserve struct {
	memoryReserveLock      sync.Mutex
	memoryReserveMemory    []byte
	memoryReserveCollector gc.State
}

var programMemoryReserve memoryReserve

// memoryReserveTake returns the reserved memory, emptied, when it holds
// memoryCapacityBytes bytes, or nil. It gives prgrm the reserved collector
// scratch when prgrm has none.
// GCREACH: hands over the collector scratch, see docs/GarbageCollector.md.
func memoryReserveTake(prgrm *CXProgram, memoryCapacityBytes valuetypes.Pointer) []byte {
	reserve := &programMemoryReserve
	reserve.memoryReserveLock.Lock()
	defer reserve.memoryReserveLock.Unlock()
	if prgrm.Heap.Collector.StateStarts == nil {
		prgrm.Heap.Collector = reserve.memoryReserveCollector
		reserve.memoryReserveCollector = gc.State{}
	}
	memory := reserve.memoryReserveMemory
	if valuetypes.IntToPtrCast(cap(memory)) < memoryCapacityBytes {
		return nil
	}
	reserve.memoryReserveMemory = nil
	return memory[:0]
}

// ProgramMemoryRelease gives the memory and the collector scratch of prgrm
// to the next program that RunPrepare sizes, so programs loaded one after
// another in a process allocate the heap cap once (D106). prgrm must not run
// or be read again, as its memory is gone.
// GCREACH: takes the collector scratch, see docs/GarbageCollector.md.
func ProgramMemoryRelease(prgrm *CXProgram) {
	if prgrm == nil {
		return
	}
	reserve := &programMemoryReserve
	reserve.memoryReserveLock.Lock()
	defer reserve.memoryReserveLock.Unlock()
	if cap(prgrm.Memory) > cap(reserve.memoryReserveMemory) {
		reserve.memoryReserveMemory = prgrm.Memory[:0]
	}
	collector := prgrm.Heap.Collector
	if !collector.StateCollecting && len(collector.StateSlots) > len(reserve.memoryReserveCollector.StateSlots) {
		clear(collector.StateTypes)
		collector.StateTypes = collector.StateTypes[:0]
		reserve.memoryReserveCollector = collector
	}
	prgrm.Memory = nil
	prgrm.Heap.Collector = gc.State{}
}

// MemoryResize sets the heap of prgrm to heapSizeBytes bytes, at most its cap.
// The heap grows into the capacity of prgrm.Memory, which zeroes the new
// bytes, and shrinks by reslicing.
func MemoryResize(prgrm *CXProgram, heapSizeBytes valuetypes.Pointer, expand bool) {
	heapCap := HeapCap(prgrm)
	if heapSizeBytes > heapCap {
		heapSizeBytes = heapCap
	}

	if heapSizeBytes == prgrm.Heap.SizeBytes {
		// Then we're at the limit; we can't expand anymore.
		// We can only hope that the free memory is enough for the CX program to continue running.
		return
	}

	end := prgrm.Heap.StartsAt + heapSizeBytes
	if expand {
		if valuetypes.IntToPtrCast(cap(prgrm.Memory)) < end {
			// A program that EnsureMinimumHeapSize did not size.
			heapMemoryReserve(prgrm)
		}
		memorySizeBytes := len(prgrm.Memory)
		prgrm.Memory = prgrm.Memory[:end]
		clear(prgrm.Memory[memorySizeBytes:])
	} else {
		prgrm.Memory = prgrm.Memory[:end]
	}
	prgrm.Heap.SizeBytes = heapSizeBytes
}

// SequenceAllocate allocates sizeBytes bytes on the heap and returns their address.
// It never collects. When the heap is full it grows it, up to the heap
// cap, and past that raises RuntimeOutOfMemory and returns 0, and the
// caller writes nothing. The bytes count toward
// Heap.Pressure, which the next GarbageCollectorCheck reads.
// GCREACH: grows the heap and adds to the GC pressure,
// see docs/GarbageCollector.md.
func SequenceAllocate(prgrm *CXProgram, sizeBytes valuetypes.Pointer) valuetypes.Pointer {
	address := prgrm.Heap.Pointer
	free := address + sizeBytes
	if free > prgrm.Heap.SizeBytes {
		if free > HeapCap(prgrm) || free < address {
			HeapOutOfMemory(prgrm, uint64(sizeBytes))
			return 0
		}
		// Growing to leave MinHeapFreeRatio free keeps the next
		// allocations from growing it again before the next collection.
		grown := max(free, valuetypes.F32ToPtrCast(float32(free)/(1.0-prgrm.ProgramHeapFreeRatioMinimumOf())))
		MemoryResize(prgrm, grown, true)
	}
	prgrm.Heap.Pointer = free
	prgrm.Heap.Pressure += sizeBytes
	return address + prgrm.Heap.StartsAt
}

// HeapOutOfMemory raises the out of memory error of an allocation of
// request bytes that does not fit the heap cap.
func HeapOutOfMemory(prgrm *CXProgram, request uint64) {
	RuntimeFaultRaise(prgrm, RuntimeOutOfMemory{RuntimeOutOfMemoryRequest: request, RuntimeOutOfMemoryTaken: prgrm.Heap.Pointer, RuntimeOutOfMemoryCap: HeapCap(prgrm)})
}

// StrAllocate returns a new str object holding data. It writes the object
// after the allocation, which may give prgrm a new Memory.
// GCREACH: allocates through SequenceAllocate, which adds to the GC pressure,
// see docs/GarbageCollector.md.
// VIOLATION STRHOT-281: B, only the boundary opcodes use Go strings, #412.
func StrAllocate(prgrm *CXProgram, text valuetypes.StrText) valuetypes.Pointer {
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.IntToPtrCast(len(text))
	heapObjectAddress := SequenceAllocate(prgrm, objectSizeBytes)
	if heapObjectAddress == 0 {
		return 0
	}
	valuetypes.ObjectSizeWrite(prgrm.Memory, heapObjectAddress, objectSizeBytes)
	copy(prgrm.Memory[heapObjectAddress+valuetypes.ObjectHeaderSizeBytes:heapObjectAddress+objectSizeBytes], text)
	return heapObjectAddress
}

// StrAllocateAt writes a new str object holding data and stores its address
// at address. Nothing collects inside it, so address stays valid.
// GCREACH: allocates through SequenceAllocate, which adds to the GC pressure,
// see docs/GarbageCollector.md.
// VIOLATION STRHOT-282: B, only the boundary opcodes use Go strings, #412.
func StrAllocateAt(prgrm *CXProgram, address valuetypes.Pointer, text valuetypes.StrText) {
	if heapObjectAddress := StrAllocate(prgrm, text); heapObjectAddress != 0 || len(text) == 0 {
		valuetypes.PtrWrite(prgrm.Memory, address, heapObjectAddress)
	}
}

// StrBytesAllocateAt writes a new str object holding first followed by second
// and stores its address at address. Both may be views into prgrm.Memory,
// which keeps its array while the heap grows.
// GCREACH: allocates through SequenceAllocate, which adds to the GC pressure,
// see docs/GarbageCollector.md.
func StrBytesAllocateAt(prgrm *CXProgram, address valuetypes.Pointer, first []byte, second []byte) {
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + valuetypes.IntToPtrCast(len(first)+len(second))
	heapObjectAddress := SequenceAllocate(prgrm, objectSizeBytes)
	if heapObjectAddress == 0 {
		return
	}
	valuetypes.ObjectSizeWrite(prgrm.Memory, heapObjectAddress, objectSizeBytes)
	payload := prgrm.Memory[heapObjectAddress+valuetypes.ObjectHeaderSizeBytes : heapObjectAddress+objectSizeBytes]
	copy(payload[copy(payload, first):], second)
	valuetypes.PtrWrite(prgrm.Memory, address, heapObjectAddress)
}

// heapPressureLimit is the bytes the program may allocate before the next
// collection: the free heap, but no more than half of what is left below the
// heap cap, so that a heap near its cap collects before the heap is full
// rather than stopping with an out of memory error.
// GCREACH: sets the GC pressure limit, see docs/GarbageCollector.md.
func heapPressureLimit(prgrm *CXProgram) valuetypes.Pointer {
	heap := &prgrm.Heap
	room := HeapCap(prgrm) - min(heap.Pointer, HeapCap(prgrm))
	return min(heap.SizeBytes-heap.Pointer, room/2)
}

// ProgramMemoryLimitsCopy gives prgrm the heap sizes and ratios of
// opcodetable, which the flags of cx set before the program is made.
func (prgrm *CXProgram) ProgramMemoryLimitsCopy() {
	prgrm.ProgramHeapSizeInitialBytes = opcodetable.HeapSizeInit
	prgrm.ProgramHeapFreeRatioMinimum = opcodetable.MinHeapFreeRatio
	prgrm.ProgramHeapFreeRatioMaximum = opcodetable.MaxHeapFreeRatio
}

// ProgramHeapInitialSizeOf returns the first heap size of prgrm, or
// opcodetable.HeapSizeInit for a program made without ProgramMemoryLimitsCopy.
func (prgrm *CXProgram) ProgramHeapInitialSizeOf() valuetypes.Pointer {
	if prgrm.ProgramHeapSizeInitialBytes == 0 {
		return opcodetable.HeapSizeInit
	}
	return prgrm.ProgramHeapSizeInitialBytes
}

// ProgramHeapFreeRatioMinimumOf returns the free part of the heap below
// which prgrm grows it, or opcodetable.MinHeapFreeRatio when it has none.
func (prgrm *CXProgram) ProgramHeapFreeRatioMinimumOf() float32 {
	if prgrm.ProgramHeapFreeRatioMinimum == 0 {
		return opcodetable.MinHeapFreeRatio
	}
	return prgrm.ProgramHeapFreeRatioMinimum
}

// ProgramHeapFreeRatioMaximumOf returns the free part of the heap above
// which prgrm shrinks it, or opcodetable.MaxHeapFreeRatio when it has none.
func (prgrm *CXProgram) ProgramHeapFreeRatioMaximumOf() float32 {
	if prgrm.ProgramHeapFreeRatioMaximum == 0 {
		return opcodetable.MaxHeapFreeRatio
	}
	return prgrm.ProgramHeapFreeRatioMaximum
}

// ProgramStackSizeOf returns the stack size of prgrm, Stack.Size, or
// opcodetable.StackSize for a program that has none.
func (prgrm *CXProgram) ProgramStackSizeOf() valuetypes.Pointer {
	if prgrm.Stack.SizeBytes == 0 {
		return opcodetable.StackSizeBytes
	}
	return prgrm.Stack.SizeBytes
}
