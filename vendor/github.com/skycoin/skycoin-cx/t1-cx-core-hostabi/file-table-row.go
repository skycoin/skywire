package hostabi

// fileTableRow is one open file. fileTableRowResource is the number the host
// gave it.
type fileTableRow struct {
	fileTableRowResource   int64
	fileTableRowGeneration uint32
	fileTableRowAccess     FileAccess
}
