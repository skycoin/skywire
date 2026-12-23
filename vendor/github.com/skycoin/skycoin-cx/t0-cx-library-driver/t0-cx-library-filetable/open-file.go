package filetable

// File is an open file of a file system backing, an *os.File for the OS
// backing and an in memory file for the ram disk, see
// t1-cx-runtime-sandbox.FileSystem.
type File interface {
	Read(buffer []byte) (int, error)
	Write(buffer []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
	Sync() error
	Close() error
}
