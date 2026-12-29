package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// State is the scratch memory of the collection. StatePrepare
// allocates it once for the heap cap, so a collection allocates nothing.
type State struct {
	// StateStarts has a bit for each byte of the heap, set where an
	// object starts.
	StateStarts []uint64
	// StateSlots has a bit for each byte of memory, set where the mark
	// read a reference. Its set bits are the references to update, in
	// address order.
	StateSlots []uint64
	// StateSlotWords has a bit for each word of StateSlots that holds a
	// set bit, and StateSlotHigh is the highest such word.
	StateSlotWords []uint64
	StateSlotHigh  int
	// StateWork holds heap objects to walk with the type that the
	// forwarding address field of their header names while the mark runs.
	StateWork []valuetypes.Pointer
	// StateWorkOverflow is set when an object did not fit StateWork
	// and was left gcMarkPending.
	StateWorkOverflow bool
	// StateCollecting is set while a collection runs. A collection that did
	// not finish leaves the bitmaps dirty, so the scratch is not reused.
	StateCollecting bool
	// StateViews holds the pointers into an object, and those to an object
	// already queued with another type, that the mark has yet to follow.
	StateViews []Visit
	// StateTypes are the pointer and slice GCTypes, by TypeIndex-1.
	StateTypes []*Type
}

// StateWorkSize is the entries of StateWork for a heap cap. A full
// StateWork leaves objects for a scan of the heap.
func StateWorkSize(heapCap valuetypes.Pointer) int {
	return max(256, int(heapCap/1024))
}

// StateViewsSize is the entries of StateViews for a memory size. More
// pointers into objects pending at once grow it, the one Go allocation a
// collection can make (D97).
func StateViewsSize(memorySizeBytes valuetypes.Pointer) int {
	return max(256, int(memorySizeBytes/512))
}

// StatePrepare allocates the scratch of state for a heap of at most
// heapCap bytes in a memory of at most memorySizeBytes bytes. It allocates
// nothing when state already fits them.
func StatePrepare(state *State, heapCap valuetypes.Pointer, memorySizeBytes valuetypes.Pointer) {
	if words := int(heapCap/64) + 1; len(state.StateStarts) < words {
		state.StateStarts = make([]uint64, words)
	}
	if words := int(memorySizeBytes/64) + 1; len(state.StateSlots) < words {
		state.StateSlots = make([]uint64, words)
		state.StateSlotWords = make([]uint64, words/64+1)
	}
	if workCount := StateWorkSize(heapCap); cap(state.StateWork) < workCount {
		state.StateWork = make([]valuetypes.Pointer, 0, workCount)
	}
	if viewCount := StateViewsSize(memorySizeBytes); cap(state.StateViews) < viewCount {
		state.StateViews = make([]Visit, 0, viewCount)
	}
}

// StateTypeAdd gives the pointer or slice type t its TypeIndex.
func StateTypeAdd(state *State, t *Type) {
	state.StateTypes = append(state.StateTypes, t)
	t.TypeIndex = valuetypes.IntToPtrCast(len(state.StateTypes))
}
