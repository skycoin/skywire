package opcodes

// The random library draws from here, discouraged unseeded as it breaks
// self-containment. A generator written in CX from a seed argument replays.

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file only
	// asks the host of the program, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// randomBelow returns a number in [0, n), n above 0.
func randomBelow(prgrm *ast.CXProgram, n uint64) uint64 {
	for {
		below, accepted := hostabi.RandomNumberReduce(randomUint64(prgrm), n)
		if accepted || prgrm.RuntimeFaultRaised() {
			return below
		}
	}
}

// randomUint64 returns 64 random bits from the host of prgrm.
func randomUint64(prgrm *ast.CXProgram) uint64 {
	return uint64(prgrm.ProgramHostNumberRead(hostabi.CommandTypeRandomI64Generate))
}

// randomInRange returns a number in [minimum, maximum), or
// 0 when the range is empty, for the signed rand opcodes.
func randomInRange(prgrm *ast.CXProgram, minimum int64, maximum int64) int64 {
	if maximum <= minimum {
		return 0
	}
	return minimum + int64(randomBelow(prgrm, uint64(maximum-minimum)))
}
