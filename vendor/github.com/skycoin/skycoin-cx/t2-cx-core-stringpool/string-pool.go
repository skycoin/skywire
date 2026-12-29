package stringpool

import (
	"bytes"
	"unsafe"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
)

// StringPool holds every interned string in one byte arena, with the offset
// and length of each slot. No Go string is stored. StringPoolBuckets is an
// open addressed hash table of slot+1 by the FNV-1a hash of the bytes, 0 for
// an empty bucket, with a power of two length, see D139 on #412.
type StringPool struct {
	StringPoolArena   []byte
	StringPoolOffsets []uint32
	StringPoolLengths []uint32
	StringPoolBuckets []uint32
	StringPoolFrozen  bool
	// StringPoolSlotCountMax is the most strings the pool holds, 0 for
	// objmodel.GidCapMax. A test sets it to fill a pool.
	StringPoolSlotCountMax uint32
	// StringPoolRunInvariant is the run a failed check ends. It is nil in a
	// pool of one library call, whose failure still unwinds to the edge of its run.
	StringPoolRunInvariant *assert.RunInvariantState
}

// StringPoolInit sets up an empty pool with room for slotCap strings and
// arenaCap bytes before the first growth.
func (pool *StringPool) StringPoolInit(slotCap int, arenaCap int) {
	pool.StringPoolArena = make([]byte, 0, arenaCap)
	pool.StringPoolOffsets = make([]uint32, 0, slotCap)
	pool.StringPoolLengths = make([]uint32, 0, slotCap)
	buckets := stringPoolBucketsMinimum
	for buckets < 2*slotCap {
		buckets *= 2
	}
	pool.StringPoolBuckets = make([]uint32, buckets)
	pool.StringPoolFrozen = false
}

// StringPoolIntern returns the Gid of bytes, interning them on first use.
// The empty string is StringGidNil. It asserts on a frozen or full pool, so
// a pool that a running program fills uses StringPoolInternBounded.
func (pool *StringPool) StringPoolIntern(bytes []byte) StringGid {
	gid, room := pool.StringPoolInternBounded(bytes)
	if !room {
		stringPoolFullReport(pool.StringPoolRunInvariant, len(pool.StringPoolOffsets), len(pool.StringPoolArena))
	}
	return gid
}

// StringPoolInternBounded is StringPoolIntern, but reports false and leaves
// the pool as it was when the pool has no room for bytes.
func (pool *StringPool) StringPoolInternBounded(bytes []byte) (StringGid, bool) {
	if pool.StringPoolFrozen {
		stringPoolInternFrozenReport(pool.StringPoolRunInvariant, bytes)
	}
	if len(bytes) == 0 {
		return StringGidNil, true
	}
	if len(pool.StringPoolBuckets) == 0 {
		pool.StringPoolBuckets = make([]uint32, stringPoolBucketsMinimum)
	}
	bucket, found := pool.stringPoolBucketFind(bytes)
	if found {
		return stringPoolGidOf(pool.StringPoolBuckets[bucket] - 1), true
	}
	slot := len(pool.StringPoolOffsets)
	slotCountMax := objmodel.GidCapMax
	if pool.StringPoolSlotCountMax != 0 {
		slotCountMax = uint64(pool.StringPoolSlotCountMax)
	}
	if uint64(slot) >= slotCountMax || uint64(len(pool.StringPoolArena))+uint64(len(bytes)) > uint64(^uint32(0)) {
		return StringGidNil, false
	}
	pool.StringPoolOffsets = append(pool.StringPoolOffsets, uint32(len(pool.StringPoolArena)))
	pool.StringPoolLengths = append(pool.StringPoolLengths, uint32(len(bytes)))
	pool.StringPoolArena = append(pool.StringPoolArena, bytes...)
	pool.StringPoolBuckets[bucket] = uint32(slot) + 1
	if 2*(slot+1) > len(pool.StringPoolBuckets) {
		pool.stringPoolBucketsGrow()
	}
	return stringPoolGidOf(uint32(slot)), true
}

// StringPoolFind returns the Gid of text without interning it, and false
// when it was never interned.
func (pool *StringPool) StringPoolFind(text []byte) (StringGid, bool) {
	if len(text) == 0 {
		return StringGidNil, true
	}
	if len(pool.StringPoolBuckets) == 0 {
		return StringGidNil, false
	}
	bucket, found := pool.stringPoolBucketFind(text)
	if !found {
		return StringGidNil, false
	}
	return stringPoolGidOf(pool.StringPoolBuckets[bucket] - 1), true
}

// stringPoolBucketFind returns the bucket that holds text, or the empty
// bucket where it goes and false.
func (pool *StringPool) stringPoolBucketFind(text []byte) (int, bool) {
	mask := uint32(len(pool.StringPoolBuckets) - 1)
	for bucket := stringPoolHash(text) & mask; ; bucket = (bucket + 1) & mask {
		entry := pool.StringPoolBuckets[bucket]
		if entry == 0 {
			return int(bucket), false
		}
		if bytes.Equal(pool.stringPoolSlotBytes(entry-1), text) {
			return int(bucket), true
		}
	}
}

// stringPoolBucketsGrow doubles the hash table and places every slot again.
func (pool *StringPool) stringPoolBucketsGrow() {
	pool.StringPoolBuckets = make([]uint32, 2*len(pool.StringPoolBuckets))
	mask := uint32(len(pool.StringPoolBuckets) - 1)
	for slot := range pool.StringPoolOffsets {
		bucket := stringPoolHash(pool.stringPoolSlotBytes(uint32(slot))) & mask
		for pool.StringPoolBuckets[bucket] != 0 {
			bucket = (bucket + 1) & mask
		}
		pool.StringPoolBuckets[bucket] = uint32(slot) + 1
	}
}

func (pool *StringPool) stringPoolSlotBytes(slot uint32) []byte {
	offset := pool.StringPoolOffsets[slot]
	end := offset + pool.StringPoolLengths[slot]
	return pool.StringPoolArena[offset:end:end]
}

// StringPoolFreeze ends interning. It is called when compilation ends, and the
// VM runs only on a frozen pool.
func (pool *StringPool) StringPoolFreeze() {
	pool.StringPoolFrozen = true
}

// StringPoolBytes returns a view into the arena of the string gid names. The
// caller must not write to it. StringGidNil gives an empty slice.
func (pool *StringPool) StringPoolBytes(gid StringGid) []byte {
	if gid == StringGidNil {
		return nil
	}
	slot := objmodel.GidIndex(int64(gid))
	if objmodel.GidTypeTag(int64(gid)) != StringGidTypeTag || objmodel.GidGeneration(int64(gid)) != objmodel.GidGenerationFirst || uint64(slot) >= uint64(len(pool.StringPoolOffsets)) {
		objmodel.GidFirstGenerationFailureReport(pool.StringPoolRunInvariant, int64(gid), StringGidTypeTag, len(pool.StringPoolOffsets))
	}
	return pool.stringPoolSlotBytes(slot)
}

// StringPoolLen returns the number of interned strings.
func (pool *StringPool) StringPoolLen() int {
	return len(pool.StringPoolOffsets)
}

// StringPoolText returns the string gid names as a Go string that views the
// arena, so it does not allocate. Arena bytes are never written again, which
// keeps the view valid for as long as it is held. It is for boundary code
// that still takes strings, such as diagnostics and the string keyed maps.
// VIOLATION STRHOT-278: B, name text for compiler code run by an opcode, #412.
func (pool *StringPool) StringPoolText(gid StringGid) string {
	bytes := pool.StringPoolBytes(gid)
	if len(bytes) == 0 {
		return ""
	}
	return unsafe.String(&bytes[0], len(bytes))
}

// StringPoolReset empties the pool and keeps its arrays, for a pool that
// holds the text of one call. No Gid it gave names a string afterwards.
func (pool *StringPool) StringPoolReset() {
	pool.StringPoolArena = pool.StringPoolArena[:0]
	pool.StringPoolOffsets = pool.StringPoolOffsets[:0]
	pool.StringPoolLengths = pool.StringPoolLengths[:0]
	clear(pool.StringPoolBuckets)
	pool.StringPoolFrozen = false
}

// StringPoolArenaFree returns the empty slice at the end of the arena. A
// caller may append the bytes of its next StringPoolIntern to it, so that
// building them takes no other buffer.
func (pool *StringPool) StringPoolArenaFree() []byte {
	return pool.StringPoolArena[len(pool.StringPoolArena):]
}
