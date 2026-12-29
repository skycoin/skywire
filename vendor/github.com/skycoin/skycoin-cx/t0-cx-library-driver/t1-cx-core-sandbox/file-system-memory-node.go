package sandbox

// fileSystemMemoryNode is a file or a directory of the ram disk.
type fileSystemMemoryNode struct {
	fileSystemMemoryNodeDirectory bool
	fileSystemMemoryNodeContent   []byte
}
