// Package stringpool interns the names of the compiler IR, see #413 and
// docs/ObjectModel.md. A StringGid names one interned byte string, and equal
// strings have equal Gids, so comparing two names is comparing two integers.
package stringpool

import (
	"fmt"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
)

const (
	StringGidTypeTag objmodel.TypeTag = gidtag.String
	StringGidNil     StringGid        = 0
)

// stringPoolBucketsMinimum is the smallest hash table, in buckets.
const stringPoolBucketsMinimum = 16

// stringPoolHash is the 32 bit FNV-1a hash of text,
// see https://datatracker.ietf.org/doc/html/draft-eastlake-fnv section 2.
func stringPoolHash(text []byte) uint32 {
	hash := uint32(2166136261)
	for _, b := range text {
		hash ^= uint32(b)
		hash *= 16777619
	}
	return hash
}

func stringPoolGidOf(slot uint32) StringGid {
	return StringGid(gidtag.GidOfSlot(uint8(StringGidTypeTag), objmodel.GidGenerationFirst, slot))
}

// stringPoolInternFrozenReport asserts the StringPoolIntern of text on a
// frozen pool.
// STRHOT REPORTER: builds the assert text from the bytes, #412.
//
//go:noinline
func stringPoolInternFrozenReport(run *assert.RunInvariantState, text []byte) {
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("StringPoolIntern of %q on a frozen pool", string(text))))
}

// stringPoolFullReport asserts a pool that holds slots strings in an arena
// of arenaSizeBytes bytes and has no room for one more.
// STRHOT REPORTER: builds the assert text from the integers, #412.
//
//go:noinline
func stringPoolFullReport(run *assert.RunInvariantState, slots int, arenaSizeBytes int) {
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("StringPool full at %d strings and %d bytes", slots, arenaSizeBytes)))
}
