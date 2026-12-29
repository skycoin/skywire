package hostabi

// A gid has the library resource form, docs/GidVariants.md: the index
// in bits 0 to 31, the generation in bits 32 to 55 and the tag above them.
const (
	resourceGidGenerationShift   = 32
	resourceGidTagShift          = 56
	resourceGidGenerationMaximum = 1<<24 - 1
)

// ResourceGidMake returns the gid of a table row in its generation.
func ResourceGidMake(tag uint8, index int, generation uint32) int64 {
	return int64(tag)<<resourceGidTagShift | int64(generation)<<resourceGidGenerationShift | int64(index)
}

// ResourceGidIndex returns the row of gid, false for a gid of another tag or
// outside a table of count rows. The caller compares the generation.
func ResourceGidIndex(gid int64, tag uint8, count int) (index int, generation uint32, valid bool) {
	row := uint32(gid)
	generation = uint32(gid>>resourceGidGenerationShift) & resourceGidGenerationMaximum
	return int(row), generation, uint8(gid>>resourceGidTagShift) == tag && uint64(row) < uint64(count) && generation != 0
}

// ResourceGidGenerationNext returns the generation after generation, never 0.
func ResourceGidGenerationNext(generation uint32) uint32 {
	if generation >= resourceGidGenerationMaximum {
		return 1
	}
	return generation + 1
}
