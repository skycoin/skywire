package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// An escaped local has its frame slot offset with EscapeOffsetFlag set, and
// the slot holds its heap object. Every use copies the offset and reads through it.

// OffsetEscaped reports whether offset is the offset of an escaped local.
func OffsetEscaped(offset valuetypes.Pointer) bool {
	return offset&opcodetable.EscapeOffsetFlag != 0
}

// OffsetEscapedSlot returns the frame offset of the slot of an escaped local.
func OffsetEscapedSlot(offset valuetypes.Pointer) valuetypes.Pointer {
	return offset &^ opcodetable.EscapeOffsetFlag
}

// frameAddress returns the address of the variable at offset in the frame at
// fp. An offset outside the stack is an address already.
func frameAddress(prgrm *CXProgram, fp valuetypes.Pointer, offset valuetypes.Pointer) valuetypes.Pointer {
	if OffsetEscaped(offset) {
		return valuetypes.PtrRead(prgrm.Memory, fp+OffsetEscapedSlot(offset)) + valuetypes.ObjectHeaderSizeBytes
	}
	if offset < prgrm.Stack.SizeBytes {
		return offset + fp
	}
	return offset
}

// finalOffsetEscapedPointer is FinalOffsetGet of an escaped *T variable.
func finalOffsetEscapedPointer(prgrm *CXProgram, fp valuetypes.Pointer, argTypeSig *CXTypeSignature) valuetypes.Pointer {
	finalOffset := frameAddress(prgrm, fp, argTypeSig.Offset)
	if !argTypeSig.Deref {
		return finalOffset
	}
	finalOffset = valuetypes.PtrRead(prgrm.Memory, finalOffset)
	if finalOffset.Valid() && finalOffset >= prgrm.Heap.StartsAt {
		finalOffset += valuetypes.ObjectHeaderSizeBytes
	}
	return finalOffset
}

// EscapedAllocate gives the escaped local at offset in the frame at fp a new
// zeroed heap object of payloadSizeBytes bytes, as its declaration runs.
// GCREACH: allocates the object of an escaped local, which adds to
// the GC pressure, see docs/GarbageCollector.md.
func EscapedAllocate(prgrm *CXProgram, fp valuetypes.Pointer, offset valuetypes.Pointer, payloadSizeBytes valuetypes.Pointer) {
	objectSizeBytes := valuetypes.ObjectHeaderSizeBytes + payloadSizeBytes
	heapObjectAddress := SequenceAllocate(prgrm, objectSizeBytes)
	if heapObjectAddress == 0 {
		return
	}
	header := valuetypes.ObjectHeaderGet(prgrm.Memory, heapObjectAddress)
	for c := range header {
		header[c] = 0
	}
	valuetypes.ObjectSizeWrite(prgrm.Memory, heapObjectAddress, objectSizeBytes)
	payload := valuetypes.ObjectPayloadGet(prgrm.Memory, heapObjectAddress, payloadSizeBytes)
	for c := range payload {
		payload[c] = 0
	}
	valuetypes.PtrWrite(prgrm.Memory, fp+OffsetEscapedSlot(offset), heapObjectAddress)
}

// PointerOfAddress returns the pointer to the value at address. A pointer to
// the heap is the address less the object header, which a dereference adds.
func PointerOfAddress(prgrm *CXProgram, address valuetypes.Pointer) valuetypes.Pointer {
	if address.Valid() && address >= prgrm.Heap.StartsAt+valuetypes.ObjectHeaderSizeBytes {
		return address - valuetypes.ObjectHeaderSizeBytes
	}
	return address
}

// escapedSize is the size of the heap object of an escaped local, the size
// its frame slot would have had.
func escapedSize(prgrm *CXProgram, sig *CXTypeSignature) valuetypes.Pointer {
	if sig.Type == TypeCXArgumentDeprecate {
		return ArgSizeGet(prgrm, prgrm.CXArgGet(CXArgumentIndex(sig.Meta)))
	}
	return sig.SizeGet(prgrm, true)
}
