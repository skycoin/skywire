package opcodes

// The random library draws from here, discouraged unseeded as it breaks
// self-containment. A generator written in CX from a seed argument replays.

import (
	"math/bits"
	"math/rand"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file only reads the random
	// source of the program, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// randomBelow returns a number in [0, n), n above 0, from the seeded source
// of prgrm or from the global source of math/rand without one. The seeded
// reduction is Lemire's with rejection on 64 bits, so 32 and 64 bit hosts
// draw the same numbers, which IntN of math/rand/v2 does not promise.
func randomBelow(prgrm *ast.CXProgram, n uint64) uint64 {
	source := prgrm.ProgramRandomSource
	if source == nil {
		return uint64(rand.Int63n(int64(n)))
	}
	threshold := -n % n
	for {
		high, low := bits.Mul64(source.Uint64(), n)
		if low >= threshold {
			return high
		}
	}
}

// randomUint64 returns 64 random bits from the seeded source of prgrm, or
// from the global source of math/rand without one.
func randomUint64(prgrm *ast.CXProgram) uint64 {
	if prgrm.ProgramRandomSource == nil {
		return rand.Uint64()
	}
	return prgrm.ProgramRandomSource.Uint64()
}

// randomInRange returns a number in [minimum, maximum), or
// 0 when the range is empty, for the signed rand opcodes.
func randomInRange(prgrm *ast.CXProgram, minimum int64, maximum int64) int64 {
	if maximum <= minimum {
		return 0
	}
	return minimum + int64(randomBelow(prgrm, uint64(maximum-minimum)))
}
