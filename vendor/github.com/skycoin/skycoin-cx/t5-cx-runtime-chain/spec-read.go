package chain

import (
	"math"

	textsections "github.com/skycoin/skycoin-cx/t0-cx-core-textsections"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// SpecStepLimitDefault is the step_limit cx chain spec prints, about 245
// times the longest step of the examples, a genetic.cx call of 40799 steps,
// and under a second of the native old loop, see docs/Chain.md.
const SpecStepLimitDefault = 10_000_000

// Versions of the chain mode rules a spec names, see docs/Chain.md. A spec
// without spec_version is version 1, and a new chain is version 2.
const (
	SpecVersionFloatHostDependentRefused = 1
	SpecVersionFloatRefused              = 2
	SpecVersionCurrent                   = SpecVersionFloatRefused
)

// chainSpecSection names the section of a chain spec file that holds its
// keys, and chainSpecCallsSection the section that lists the functions a
// call may name.
const (
	chainSpecSection      textsections.TextSectionHeaderName = "chain"
	chainSpecCallsSection textsections.TextSectionHeaderName = "calls"
)

// specMemorySize returns a memory size of a spec, which SpecRead has
// checked to be at most math.MaxInt32, as a Pointer.
func specMemorySize(sizeBytes int64) valuetypes.Pointer {
	if sizeBytes < 0 || sizeBytes > math.MaxInt32 {
		return 0
	}
	return valuetypes.Pointer(sizeBytes)
}
