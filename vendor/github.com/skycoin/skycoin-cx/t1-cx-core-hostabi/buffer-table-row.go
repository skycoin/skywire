package hostabi

// bufferTableRow is one buffer. A reference count of 0 is a free row.
type bufferTableRow struct {
	bufferTableRowAddress        int
	bufferTableRowSizeBytes      int
	bufferTableRowGeneration     uint32
	bufferTableRowReferenceCount uint32
}
