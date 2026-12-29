// Package objmodel holds the generational index of docs/ObjectModel.md. A Gid
// is an int64 with the slot index in bits 0 to 31, the generation in bits 32
// to 55 and the type tag in bits 56 to 63. A failed check ends the run that the
// manager belongs to, see docs/RunState.md.
package objmodel

import (
	"fmt"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
)

// TypeTag names the object type of a Gid, 0x01 to 0x7F.
type TypeTag uint8

const (
	GidIndexBits      = 32
	GidGenerationBits = 24
	GidTypeTagBits    = 8

	GidIndexMask      uint64 = 0x0000_0000_FFFF_FFFF
	GidHighMask       uint64 = 0xFFFF_FFFF_0000_0000
	GidGenerationMask uint64 = 0x00FF_FFFF_0000_0000
	GidTypeTagMask    uint64 = 0xFF00_0000_0000_0000

	GidGenerationShift = 32
	GidTypeTagShift    = 56

	GidGenerationFirst uint32 = 1
	GidGenerationLast  uint32 = 0x00FF_FFFF

	GidTypeTagFirst TypeTag = 0x01
	GidTypeTagLast  TypeTag = 0x7F

	GidNil int64 = 0

	// GidCapMax is the largest Cap of a manager, so a slot count fits in uint32.
	GidCapMax uint64 = GidIndexMask
)

// GidCompose builds a Gid of a manager of run. It asserts the tag, generation and index ranges.
func GidCompose(run *assert.RunInvariantState, typeTag TypeTag, generation uint32, index uint32) int64 {
	if typeTag < GidTypeTagFirst || typeTag > GidTypeTagLast || generation < GidGenerationFirst || generation >= GidGenerationLast {
		GidComposeFailureReport(run, typeTag, generation)
	}
	return int64(uint64(typeTag)<<GidTypeTagShift | uint64(generation)<<GidGenerationShift | uint64(index))
}

// GidComposeFailureReport asserts the failed range check of GidCompose.
// STRHOT REPORTER: builds the assert text from the integers, #412.
//
//go:noinline
func GidComposeFailureReport(run *assert.RunInvariantState, typeTag TypeTag, generation uint32) {
	if typeTag < GidTypeTagFirst || typeTag > GidTypeTagLast {
		assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("Gid type tag %#x outside %#x to %#x", typeTag, GidTypeTagFirst, GidTypeTagLast)))
	}
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("Gid generation %#x outside %#x to %#x", generation, GidGenerationFirst, GidGenerationLast-1)))
}

// GidIndex returns bits 0 to 31.
func GidIndex(gid int64) uint32 {
	return uint32(uint64(gid) & GidIndexMask)
}

// GidGeneration returns bits 32 to 55, the type tag masked out.
func GidGeneration(gid int64) uint32 {
	return uint32((uint64(gid) & GidGenerationMask) >> GidGenerationShift)
}

// GidTypeTag returns bits 56 to 63.
func GidTypeTag(gid int64) TypeTag {
	return TypeTag((uint64(gid) & GidTypeTagMask) >> GidTypeTagShift)
}

// GidAssertFailure is the cold path of a manager's Release and of the Gid
// reporters. It asserts
// the first failed check of gid and returns when gid is positive, carries
// typeTag and indexes a slot below capacity, so the manager then reports a
// slot that is not live or a stale generation.
//
//go:noinline
func GidAssertFailure(run *assert.RunInvariantState, gid int64, typeTag TypeTag, capacity int) {
	if gid <= GidNil {
		assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%s Gid %#x is nil or negative", GidTypeTagNameTable[typeTag], gid)))
	}
	if GidTypeTag(gid) != typeTag {
		assert.RunInvariantTrue(run, false, assert.ViolationText(
			fmt.Sprintf("%s Gid %#x has type tag %#x, want %#x", GidTypeTagNameTable[typeTag], gid, GidTypeTag(gid), typeTag)))

	}
	if uint64(GidIndex(gid)) >= uint64(capacity) {
		assert.RunInvariantTrue(run, false, assert.ViolationText(
			fmt.Sprintf("%s Gid %#x has index %d, Cap is %d", GidTypeTagNameTable[typeTag], gid, GidIndex(gid), capacity)))

	}
}

// GidGetFailureReport asserts the failed check of a generated manager's Get
// of gid, given the Cap and the Live and Generations slices of the manager.
// STRHOT REPORTER: builds the assert text from the integers, #412.
//
//go:noinline
func GidGetFailureReport(run *assert.RunInvariantState, gid int64, typeTag TypeTag, capacity int, live []bool, generations []uint32) {
	GidAssertFailure(run, gid, typeTag, capacity)
	index := GidIndex(gid)
	if !live[index] {
		assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%sGet of slot %d, which is not live, a stale Gid %#x", GidTypeTagNameTable[typeTag], index, gid)))
	}
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%sGet of a stale Gid %#x, slot %d is at generation %d", GidTypeTagNameTable[typeTag], gid, index, generations[index])))
}

// GidMngInitFailureReport asserts the failed check of a generated
// manager's MngInit, given its Len and the capacity asked for.
// STRHOT REPORTER: builds the assert text from the integers, #412.
//
//go:noinline
func GidMngInitFailureReport(run *assert.RunInvariantState, typeTag TypeTag, objectCount int, capacity int) {
	if objectCount != 0 {
		assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%sMngInit on a manager holding %d objects", GidTypeTagNameTable[typeTag], objectCount)))
	}
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%sMngInit capacity %d outside 0 to %d", GidTypeTagNameTable[typeTag], capacity, GidCapMax)))
}

// GidFirstGenerationFailureReport asserts the failed check of a Gid that
// must carry typeTag, GidGenerationFirst and an index below capacity, as
// the Gids of the string pool and the source files do.
// STRHOT REPORTER: builds the assert text from the integers, #412.
//
//go:noinline
func GidFirstGenerationFailureReport(run *assert.RunInvariantState, gid int64, typeTag TypeTag, capacity int) {
	GidAssertFailure(run, gid, typeTag, capacity)
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("%s Gid %#x has generation %#x, want %#x", GidTypeTagNameTable[typeTag], gid, GidGeneration(gid), GidGenerationFirst)))
}

// GidTypeTagNameTable names the object type of each type tag, from the
// generated gidtag.NameTable. An unused tag has an empty name.
var GidTypeTagNameTable = gidtag.NameTable
