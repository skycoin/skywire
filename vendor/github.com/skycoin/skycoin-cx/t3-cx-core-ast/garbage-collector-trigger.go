package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	gc "github.com/skycoin/skycoin-cx/t2-cx-core-gc"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
)

// GarbageCollectorCheck reports whether the heap has taken more bytes since
// the last collection than it had free then. The old loop calls it once per
// step, so it reads two fields and allocates nothing.
// GCREACH: reads the GC pressure, see docs/GarbageCollector.md.
func GarbageCollectorCheck(prgrm *CXProgram) bool {
	return prgrm.Heap.Pressure > prgrm.Heap.PressureLimit
}

// GarbageCollectorPrepare builds the roots of the globals and of every
// function and allocates the scratch of the collector and the frames of the
// root table for the heap cap, once before the run (D42). It allocates
// nothing for a program it prepared.
// GCREACH: builds the root table and the collector scratch,
// see docs/GarbageCollector.md.
func GarbageCollectorPrepare(prgrm *CXProgram) {
	memorySizeBytes := valuetypes.IntToPtrCast(cap(prgrm.Memory))
	GarbageCollectorRootsPrepare(prgrm, memorySizeBytes-prgrm.Heap.StartsAt, memorySizeBytes)
}

// GarbageCollectorTrigger collects the heap at a safe point of the old loop,
// between two steps, where every root is in a global or a frame slot. It
// hands the collector a root table and the heap, then resizes the heap to
// keep MinHeapFreeRatio to MaxHeapFreeRatio of it free. It allocates
// nothing, as GarbageCollectorPrepare built the roots and the scratch.
// GCREACH: builds the root table and runs the collector,
// see docs/GarbageCollector.md.
func GarbageCollectorTrigger(prgrm *CXProgram) {
	heap := &prgrm.Heap
	roots := &heap.Roots
	roots.RootTableGlobals = gcGlobalRoots(prgrm)
	roots.RootTableStackSizeBytes = prgrm.Stack.SizeBytes
	frames := roots.RootTableFrames[:0]
	// After the last return CallStackTop is invalid and no frame is live.
	for c := valuetypes.Pointer(0); prgrm.CallStackTop.Valid() && c <= prgrm.CallStackTop; c++ {
		call := &prgrm.CallStack[c]
		// A callback a native pushes onto CallStack has no operator.
		if call.Function == CXFunctionGidNil {
			continue
		}
		frames = append(frames, gc.RootFrame{RootFramePointer: call.FramePointer, RootFrameRoots: gcFrameRoots(prgrm, prgrm.CxIrState.CXFunctionMng.CXFunctionGet(call.Function))})
	}
	roots.RootTableFrames = frames
	previous := prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHeapCollect)
	heap.Pointer = gc.GarbageCollectorCollect(prgrm.Memory, heap.StartsAt, heap.Pointer, roots, &heap.Collector)
	heapFreeRatioKeep(prgrm)
	heap.Pressure = 0
	heap.PressureLimit = heapPressureLimit(prgrm)
	prgrm.CxRunState.CxRunStateCodeSet(previous)
}

// heapFreeRatioKeep grows the heap when less than MinHeapFreeRatio of it
// is free and shrinks it, never below HeapSizeInit, when more than
// MaxHeapFreeRatio is.
func heapFreeRatioKeep(prgrm *CXProgram) {
	used := prgrm.Heap.Pointer
	free := 1.0 - float32(used)/float32(prgrm.Heap.SizeBytes)
	if free < prgrm.ProgramHeapFreeRatioMinimumOf() {
		// GCREACH: grows the heap after a collection,
		// see docs/GarbageCollector.md.
		MemoryResize(prgrm, valuetypes.F32ToPtrCast(float32(used)/(1.0-prgrm.ProgramHeapFreeRatioMinimumOf())), true)
	}
	if free > prgrm.ProgramHeapFreeRatioMaximumOf() {
		heapSizeBytes := valuetypes.F32ToPtrCast(float32(used) / (1.0 - prgrm.ProgramHeapFreeRatioMaximumOf()))
		if heapSizeBytes > prgrm.ProgramHeapInitialSizeOf() {
			// GCREACH: shrinks the heap after a collection,
			// see docs/GarbageCollector.md.
			MemoryResize(prgrm, heapSizeBytes, false)
		}
	}
}

// GarbageCollectorRootsPrepare builds the roots of the globals and of every
// function and the collector scratch for a run of prgrm, on the old loop or
// vm, whose memory holds memorySizeBytes bytes and whose heap grows to heapCap,
// before the run.
// GCREACH: builds the roots and the collector scratch,
// see docs/GarbageCollector.md "The vm".
func GarbageCollectorRootsPrepare(prgrm *CXProgram, heapCap valuetypes.Pointer, memorySizeBytes valuetypes.Pointer) {
	heap := &prgrm.Heap
	cache := gcTypeCache(prgrm)
	gcGlobalRoots(prgrm)
	if functions := prgrm.CXProgramFunctionSlotCount(); cache.GCTypeCacheFunctions != functions {
		for i := 0; i < functions; i++ {
			if fn := prgrm.CXProgramFunctionSlotLive(i); fn != nil {
				gcFrameRoots(prgrm, fn)
			}
		}
		cache.GCTypeCacheFunctions = functions
	}
	if cap(heap.Roots.RootTableFrames) < len(prgrm.CallStack) {
		heap.Roots.RootTableFrames = make([]gc.RootFrame, 0, len(prgrm.CallStack))
	}
	gc.StatePrepare(&heap.Collector, heapCap, memorySizeBytes)
}

// GarbageCollectorVmCollect collects the heap of a vm run, from heapStartsAt
// to heapStartsAt+heapPointer of memory, and returns the new heap pointer.
// The roots are the globals and frameCount frames, the function slot and
// frame pointer of frame i given by frameAt, outermost first, the frames the
// call stack of the old loop holds at the same point.
// GCREACH: builds the root table of a vm run and runs the collector,
// see docs/GarbageCollector.md "The vm".
func GarbageCollectorVmCollect(prgrm *CXProgram, memory []byte, heapStartsAt valuetypes.Pointer, heapPointer valuetypes.Pointer, frameCount int, frameAt func(int) (uint32, uint32)) valuetypes.Pointer {
	heap := &prgrm.Heap
	roots := &heap.Roots
	roots.RootTableGlobals = gcGlobalRoots(prgrm)
	roots.RootTableStackSizeBytes = prgrm.Stack.SizeBytes
	frames := roots.RootTableFrames[:0]
	for i := 0; i < frameCount; i++ {
		function, framePointer := frameAt(i)
		fn := prgrm.CXProgramFunctionSlotLive(int(function))
		frames = append(frames, gc.RootFrame{RootFramePointer: valuetypes.Pointer(framePointer), RootFrameRoots: gcFrameRoots(prgrm, fn)})
	}
	roots.RootTableFrames = frames
	return gc.GarbageCollectorCollect(memory, heapStartsAt, heapPointer, roots, &heap.Collector)
}
