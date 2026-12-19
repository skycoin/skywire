package sandbox

// FileSystemEntry is one entry of a directory, its name and whether it is a
// directory. It holds no size, mode or time, so no backing leaks them.
type FileSystemEntry struct {
	FileSystemEntryName      FileSystemPathText
	FileSystemEntryDirectory bool
}
