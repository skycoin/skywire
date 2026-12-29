package hostabi

// stringTableRow is one stored string. A reference count of 0 is a free row.
type stringTableRow struct {
	stringTableRowText           []byte
	stringTableRowHash           uint32
	stringTableRowGeneration     uint32
	stringTableRowReferenceCount uint32
	// stringTableRowNext is the next row of the bucket or the free list plus 1.
	stringTableRowNext int32
}
