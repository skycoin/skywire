package gc

import (
	"math/bits"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// gcCollection is one collection of the heap from heapStartsAt to
// heapStartsAt+heapPointer in memory.
type gcCollection struct {
	memory       []byte
	heapStartsAt valuetypes.Pointer
	heapPointer  valuetypes.Pointer
	state        *State
}

// gcSlotsUpdate moves each reference the mark recorded, in address order,
// to the new address of the object it points into, and clears the record.
func (collection *gcCollection) gcSlotsUpdate() {
	state := collection.state
	memory := collection.memory
	for summary := 0; summary <= state.StateSlotHigh/64; summary++ {
		words := state.StateSlotWords[summary]
		state.StateSlotWords[summary] = 0
		for words != 0 {
			word := summary*64 + bits.TrailingZeros64(words)
			words &= words - 1
			slotBits := state.StateSlots[word]
			state.StateSlots[word] = 0
			for slotBits != 0 {
				slot := valuetypes.IntToPtrCast(word*64 + bits.TrailingZeros64(slotBits))
				slotBits &= slotBits - 1
				pointer := valuetypes.PtrRead(memory, slot)
				if heapObjectAddress, found := collection.gcObjectContaining(pointer); found {
					valuetypes.PtrWrite(memory, slot, pointer-heapObjectAddress+valuetypes.ObjectForwardingAddressRead(memory, heapObjectAddress))
				}
			}
		}
	}
}

// gcMarkValue marks what the value of Type t at address refers to.
func (collection *gcCollection) gcMarkValue(address valuetypes.Pointer, t *Type) {
	switch t.TypeKind {
	case KindPointer, KindSlice, KindStr:
		collection.gcMarkReference(address, t)
	case KindArray:
		for i := valuetypes.Pointer(0); i < t.TypeElementCount; i++ {
			collection.gcMarkValue(address+i*t.TypeElementSizeBytes, t.TypeElement)
		}
	case KindStruct:
		for _, field := range t.TypeFields {
			collection.gcMarkValue(address+field.TypeFieldOffset, field.TypeFieldType)
		}
	}
}

// gcMarkReference marks the object the pointer, slice or str at slot points
// into, records slot for the update, and queues what the object holds. A
// slot read before is skipped: CX gives a memory location one type, so the
// first read queued all it refers to.
func (collection *gcCollection) gcMarkReference(slot valuetypes.Pointer, t *Type) {
	if uint64(slot)+uint64(valuetypes.PointerSizeBytes) > uint64(len(collection.memory)) {
		return
	}
	pointer := valuetypes.PtrRead(collection.memory, slot)
	heapObjectAddress, found := collection.gcObjectContaining(pointer)
	if !found {
		return
	}
	state := collection.state
	word, bit := int(slot/64), slot%64
	if state.StateSlots[word]&(1<<bit) != 0 {
		return
	}
	state.StateSlots[word] |= 1 << bit
	state.StateSlotWords[word/64] |= 1 << (word % 64)
	state.StateSlotHigh = max(state.StateSlotHigh, word)
	if collection.memory[heapObjectAddress] == 0 {
		collection.memory[heapObjectAddress] = gcMarkLive
	}
	if t.TypeElement == nil {
		return
	}
	if pointer == heapObjectAddress && t.TypeIndex != 0 {
		// The forwarding address field holds the type the object is queued
		// with until the mark ends.
		switch valuetypes.ObjectForwardingAddressRead(collection.memory, heapObjectAddress) {
		case 0:
			valuetypes.ObjectForwardingAddressWrite(collection.memory, heapObjectAddress, t.TypeIndex)
			if len(state.StateWork) == cap(state.StateWork) {
				collection.memory[heapObjectAddress] = gcMarkPending
				state.StateWorkOverflow = true
				return
			}
			state.StateWork = append(state.StateWork, heapObjectAddress)
			return
		case t.TypeIndex:
			return
		}
	}
	// VIOLATION VMALLOC-011: grows StateViews past StateViewsSize, D97, #407.
	state.StateViews = append(state.StateViews, Visit{VisitAddress: pointer, VisitType: t})
}

// gcMarkDrain walks the queued objects and pointers until none is left,
// then scans the heap for objects left gcMarkPending, until none is.
func (collection *gcCollection) gcMarkDrain() {
	state := collection.state
	memory := collection.memory
	for {
		collection.gcMarkQueuesDrain()
		if !state.StateWorkOverflow {
			return
		}
		state.StateWorkOverflow = false
		end := collection.heapStartsAt + collection.heapPointer
		for heapObjectAddress := collection.heapStartsAt + opcodetable.NullHeapAddressOffset; heapObjectAddress < end; {
			objectSizeBytes := valuetypes.ObjectSizeRead(memory, heapObjectAddress)
			if objectSizeBytes == 0 {
				break
			}
			if memory[heapObjectAddress] == gcMarkPending {
				memory[heapObjectAddress] = gcMarkLive
				collection.gcVisit(heapObjectAddress, state.StateTypes[valuetypes.ObjectForwardingAddressRead(memory, heapObjectAddress)-1])
				collection.gcMarkQueuesDrain()
			}
			heapObjectAddress += objectSizeBytes
		}
	}
}

// gcMarkQueuesDrain walks what StateViews and StateWork hold.
func (collection *gcCollection) gcMarkQueuesDrain() {
	state := collection.state
	for {
		if n := len(state.StateViews); n > 0 {
			visit := state.StateViews[n-1]
			state.StateViews = state.StateViews[:n-1]
			collection.gcVisit(visit.VisitAddress, visit.VisitType)
			continue
		}
		n := len(state.StateWork)
		if n == 0 {
			return
		}
		heapObjectAddress := state.StateWork[n-1]
		state.StateWork = state.StateWork[:n-1]
		collection.gcVisit(heapObjectAddress, state.StateTypes[valuetypes.ObjectForwardingAddressRead(collection.memory, heapObjectAddress)-1])
	}
}

// gcVisit marks what the pointer or slice of Type t refers to. A pointer
// to the heap is the address of the value less the object header.
func (collection *gcCollection) gcVisit(pointer valuetypes.Pointer, t *Type) {
	if t.TypeKind == KindPointer {
		collection.gcMarkValue(pointer+valuetypes.ObjectHeaderSizeBytes, t.TypeElement)
		return
	}
	heapObjectAddress, _ := collection.gcObjectContaining(pointer)
	elements := pointer + valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes
	end := heapObjectAddress + valuetypes.ObjectSizeRead(collection.memory, heapObjectAddress)
	if elements > end || t.TypeElementSizeBytes == 0 {
		return
	}
	elementCount := valuetypes.PtrRead(collection.memory, pointer+valuetypes.ObjectHeaderSizeBytes+valuetypes.PointerSizeBytes)
	elementCount = min(elementCount, (end-elements)/t.TypeElementSizeBytes)
	for i := valuetypes.Pointer(0); i < elementCount; i++ {
		collection.gcMarkValue(elements+i*t.TypeElementSizeBytes, t.TypeElement)
	}
}

// gcFrameAddress returns the address of the frame variable at offset of the
// frame at framePointer. It returns false for an escaped local whose
// declaration has not run yet. An offset outside the stack is an address.
func (collection *gcCollection) gcFrameAddress(roots *RootTable, framePointer valuetypes.Pointer, offset valuetypes.Pointer) (valuetypes.Pointer, bool) {
	if offset&opcodetable.EscapeOffsetFlag == 0 {
		if offset >= roots.RootTableStackSizeBytes {
			return offset, true
		}
		return offset + framePointer, true
	}
	heapObjectAddress := valuetypes.PtrRead(collection.memory, framePointer+offset&^opcodetable.EscapeOffsetFlag)
	if heapObjectAddress < collection.heapStartsAt+opcodetable.NullHeapAddressOffset || heapObjectAddress >= collection.heapStartsAt+collection.heapPointer {
		return 0, false
	}
	return heapObjectAddress + valuetypes.ObjectHeaderSizeBytes, true
}

// gcObjectStartsBuild sets the bit of each heap object in StateStarts and
// clears its mark and forwarding address, which a new object may not.
func (collection *gcCollection) gcObjectStartsBuild() {
	starts := collection.state.StateStarts
	end := collection.heapStartsAt + collection.heapPointer
	for c := collection.heapStartsAt + opcodetable.NullHeapAddressOffset; c < end; {
		offset := c - collection.heapStartsAt
		starts[offset/64] |= 1 << (offset % 64)
		collection.memory[c] = 0
		objectSizeBytes := valuetypes.ObjectSizeRead(collection.memory, c)
		if objectSizeBytes == 0 {
			break
		}
		valuetypes.ObjectForwardingAddressWrite(collection.memory, c, 0)
		c += objectSizeBytes
	}
}

// gcObjectContaining returns the address of the heap object that pointer
// points into. A pointer inside an object, as &s[1] is, keeps it alive.
func (collection *gcCollection) gcObjectContaining(pointer valuetypes.Pointer) (valuetypes.Pointer, bool) {
	if pointer < collection.heapStartsAt+opcodetable.NullHeapAddressOffset || pointer >= collection.heapStartsAt+collection.heapPointer {
		return 0, false
	}
	starts := collection.state.StateStarts
	offset := pointer - collection.heapStartsAt
	word := int(offset / 64)
	// The starts at or below offset in its word.
	startBits := starts[word] & (2<<(offset%64) - 1)
	for startBits == 0 {
		if word == 0 {
			return 0, false
		}
		word--
		startBits = starts[word]
	}
	start := collection.heapStartsAt + valuetypes.IntToPtrCast(word*64+63-bits.LeadingZeros64(startBits))
	if pointer >= start+valuetypes.ObjectSizeRead(collection.memory, start) {
		return 0, false
	}
	return start, true
}
