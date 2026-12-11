package floatparse

// An unrounded represents an unrounded value.
type unrounded uint64

func (u unrounded) round() uint64 { return uint64((u + 1 + (u>>2)&1) >> 2) }
