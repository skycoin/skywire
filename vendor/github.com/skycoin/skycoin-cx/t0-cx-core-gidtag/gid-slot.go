package gidtag

// The first generation of a slot, and the one at which it is never used
// again, as in t1-cx-core-objmodel.
const (
	GidGenerationFirst uint32 = 1
	GidGenerationLast  uint32 = 0x00FF_FFFF
)

// GidOfSlot returns the Gid of slot index at generation, see
// docs/GidVariants.md.
func GidOfSlot(typeTag uint8, generation uint32, index uint32) int64 {
	return int64(uint64(typeTag)<<56 | uint64(generation&GidGenerationLast)<<32 | uint64(index))
}

// GidTag returns the type tag of gid.
func GidTag(gid int64) uint8 {
	return uint8(uint64(gid) >> 56)
}

// GidSlotGeneration returns the generation of gid.
func GidSlotGeneration(gid int64) uint32 {
	return uint32(uint64(gid)>>32) & GidGenerationLast
}

// GidSlotIndex returns the slot index of gid.
func GidSlotIndex(gid int64) uint32 {
	return uint32(uint64(gid))
}
