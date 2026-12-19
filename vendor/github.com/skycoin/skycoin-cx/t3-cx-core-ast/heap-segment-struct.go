package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	gc "github.com/skycoin/skycoin-cx/t2-cx-runtime-gc"
)

type HeapSegmentStruct struct {
	SizeBytes valuetypes.Pointer // This field stores the size of a CX program's heap
	StartsAt  valuetypes.Pointer // Offset at which the heap starts in a CX program's memory (normally the stack size)
	Pointer   valuetypes.Pointer // At what offset a CX program can insert a new object to the heap
	// Max is the heap cap, the most bytes the heap grows to (D42). It is
	// set when the program is compiled from -heap-max and stored in a built
	// program. EnsureMinimumHeapSize allocates memory for it once.
	Max valuetypes.Pointer
	// Pressure is the bytes allocated since the last collection.
	Pressure valuetypes.Pointer
	// PressureLimit is the free heap after the last collection. The next
	// GarbageCollectorCheck past it asks for a collection.
	PressureLimit valuetypes.Pointer
	// GlobalsOffset is the heap offset GlobalMake gives the next global.
	// Compiler only, never serialized.
	GlobalsOffset valuetypes.Pointer
	// Types holds the GCTypes of the roots, built before the run by
	// GarbageCollectorPrepare.
	Types *GCTypeCache
	// Roots is the root table of the collection running, kept for reuse.
	Roots gc.RootTable
	// Collector is the scratch memory of the collector.
	Collector gc.State
}
