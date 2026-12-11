package sandbox

// fileSystemCallName is the operation a failed call of a backing reports in
// its fs.PathError, spelled as the os package spells it.
type fileSystemCallName string

// The operations of fs.PathError that the backings report.
const (
	fileSystemCallOpen            fileSystemCallName = "openat"
	fileSystemCallRemove          fileSystemCallName = "removeat"
	fileSystemCallDirectoryCreate fileSystemCallName = "mkdirat"
	fileSystemCallDirectoryRead   fileSystemCallName = "readdirent"
	fileSystemCallRead            fileSystemCallName = "read"
	fileSystemCallWrite           fileSystemCallName = "write"
)
