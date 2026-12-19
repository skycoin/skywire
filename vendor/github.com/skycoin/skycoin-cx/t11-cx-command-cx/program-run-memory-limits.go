package cx

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// programRunMemoryLimits are the heap and stack sizes of opcodetable, which
// the flags of a ProgramRun change for its own program only.
type programRunMemoryLimits struct {
	programRunMemoryLimitsHeapInitialSizeBytes valuetypes.Pointer
	programRunMemoryLimitsHeapMaximumSizeBytes valuetypes.Pointer
	programRunMemoryLimitsStackSizeBytes       valuetypes.Pointer
	programRunMemoryLimitsHeapFreeRatioMinimum float32
	programRunMemoryLimitsHeapFreeRatioMaximum float32
}

func programRunMemoryLimitsOf() programRunMemoryLimits {
	return programRunMemoryLimits{opcodetable.HeapSizeInit, opcodetable.HeapSizeMaxBytes, opcodetable.StackSizeBytes, opcodetable.MinHeapFreeRatio, opcodetable.MaxHeapFreeRatio}
}

// programRunMemoryLimitsSet puts limits back into opcodetable. It writes only
// what differs, so a run that reads opcodetable races with nothing when the
// flags set none.
func programRunMemoryLimitsSet(limits programRunMemoryLimits) {
	if programRunMemoryLimitsOf() == limits {
		return
	}
	opcodetable.HeapSizeInit = limits.programRunMemoryLimitsHeapInitialSizeBytes
	opcodetable.HeapSizeMaxBytes = limits.programRunMemoryLimitsHeapMaximumSizeBytes
	opcodetable.StackSizeBytes = limits.programRunMemoryLimitsStackSizeBytes
	opcodetable.MinHeapFreeRatio = limits.programRunMemoryLimitsHeapFreeRatioMinimum
	opcodetable.MaxHeapFreeRatio = limits.programRunMemoryLimitsHeapFreeRatioMaximum
}
