package llvm

// funcLayout is the frame and scratch regions of a function, whether it
// takes the frame pointer fp, whether it checks the native stack pointer at
// entry, whether every path of it calls into a cycle again, and its address
// slots that hold an offset into a region kept out of cx_mem, by the pc that
// writes or reads them.
type funcLayout struct {
	funcLayoutFrame        []region
	funcLayoutScratch      []region
	funcLayoutFramePointer bool
	funcLayoutStackGuard   bool
	funcLayoutCycleEndless bool
	funcLayoutProducers    map[uint32]addressProducer
	funcLayoutUses         map[uint32]addressProducer
}
