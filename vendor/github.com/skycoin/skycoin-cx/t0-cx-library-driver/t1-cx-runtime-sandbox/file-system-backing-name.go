package sandbox

// FileSystemBackingName is a backing that cx --file-system takes.
type FileSystemBackingName string

// The names cx --file-system takes: the OS backing, the ram disk and, under
// js/wasm only, the ram disk kept in the localStorage of the js host.
const (
	FileSystemBackingOs           FileSystemBackingName = "os"
	FileSystemBackingMemory       FileSystemBackingName = "memory"
	FileSystemBackingLocalStorage FileSystemBackingName = "localstorage"
)
