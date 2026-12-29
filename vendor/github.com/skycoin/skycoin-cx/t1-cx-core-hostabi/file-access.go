package hostabi

// FileAccess is what the command that opened a file allows, 0 for a free row.
type FileAccess uint8

const (
	FileAccessRead FileAccess = iota + 1
	FileAccessWrite
	FileAccessAppend
)
