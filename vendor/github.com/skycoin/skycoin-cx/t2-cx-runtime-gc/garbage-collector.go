// Package gc is the heap collector of the old loop. It sees a root table and
// the heap, and nothing else of the program. See docs/GarbageCollector.md.
package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// The mark byte of an object header. gcMarkPending is an object the mark
// queued when StateWork was full, found again by a scan of the heap.
const (
	gcMarkLive    = 1
	gcMarkPending = 2
)

// GarbageCollectorCollect collects the heap of memory that starts at
// heapStartsAt and is used up to heapStartsAt+heapPointer. It marks every
// object reachable from roots, walking each root by its Type and
// recording each reference it reads, then gives each live object its new
// address, moves the recorded references to the new addresses and slides
// the objects down. It returns the new heap pointer. state is prepared by
// StatePrepare for the heap and memory.
func GarbageCollectorCollect(memory []byte, heapStartsAt valuetypes.Pointer, heapPointer valuetypes.Pointer, roots *RootTable, state *State) valuetypes.Pointer {
	collection := gcCollection{memory: memory, heapStartsAt: heapStartsAt, heapPointer: heapPointer, state: state}
	state.StateCollecting = true
	collection.gcObjectStartsBuild()
	state.StateWork = state.StateWork[:0]
	state.StateViews = state.StateViews[:0]
	state.StateWorkOverflow = false
	state.StateSlotHigh = 0

	for _, root := range roots.RootTableGlobals {
		collection.gcMarkValue(root.RootOffset, root.RootType)
	}
	for _, frame := range roots.RootTableFrames {
		for _, root := range frame.RootFrameRoots {
			if address, found := collection.gcFrameAddress(roots, frame.RootFramePointer, root.RootOffset); found {
				collection.gcMarkValue(address+root.RootInner, root.RootType)
			}
		}
	}
	collection.gcMarkDrain()

	forward := opcodetable.NullHeapAddressOffset
	end := heapStartsAt + heapPointer
	for heapObjectAddress := heapStartsAt + opcodetable.NullHeapAddressOffset; heapObjectAddress < end; {
		objectSizeBytes := valuetypes.ObjectSizeRead(memory, heapObjectAddress)
		if objectSizeBytes == 0 {
			break
		}
		if memory[heapObjectAddress] == gcMarkLive {
			valuetypes.ObjectForwardingAddressWrite(memory, heapObjectAddress, heapStartsAt+forward)
			forward += objectSizeBytes
		}
		heapObjectAddress += objectSizeBytes
	}

	collection.gcSlotsUpdate()

	for heapObjectAddress := heapStartsAt + opcodetable.NullHeapAddressOffset; heapObjectAddress < end; {
		objectSizeBytes := valuetypes.ObjectSizeRead(memory, heapObjectAddress)
		if objectSizeBytes == 0 {
			break
		}
		if memory[heapObjectAddress] == gcMarkLive {
			memory[heapObjectAddress] = 0
			to := valuetypes.ObjectForwardingAddressRead(memory, heapObjectAddress)
			copy(memory[to:to+objectSizeBytes], memory[heapObjectAddress:heapObjectAddress+objectSizeBytes])
		}
		heapObjectAddress += objectSizeBytes
	}
	clear(state.StateStarts[:heapPointer/64+1])
	state.StateCollecting = false
	return forward
}
