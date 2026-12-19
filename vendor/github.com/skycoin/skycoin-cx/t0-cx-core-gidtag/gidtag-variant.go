package gidtag

// Variant is the bit layout of a Gid. Bits 0 to 31 are the index and 56 to
// 63 the tag in every variant, the variants differ in bits 32 to 55.
type Variant uint8

const (
	// VariantObject has a 24 bit generation that changes on each release.
	VariantObject Variant = 1
	// VariantInterned is never released, its generation stays 1.
	VariantInterned Variant = 2
	// VariantType has the kind in bits 32 to 39 and a 16 bit generation in
	// 40 to 55, see decision D153.
	VariantType Variant = 3
	// VariantLibraryResource has the object layout. A system library
	// releases its slot when the resource is closed.
	VariantLibraryResource Variant = 4
)
