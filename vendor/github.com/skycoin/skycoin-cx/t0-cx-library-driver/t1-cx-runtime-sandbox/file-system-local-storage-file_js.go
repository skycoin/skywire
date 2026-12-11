//go:build js

package sandbox

// fileSystemLocalStorageFile is an open file of the local storage backing,
// a ram disk file that saves after every write.
type fileSystemLocalStorageFile struct {
	fileSystemLocalStorageFileMemory *fileSystemMemoryFile
	fileSystemLocalStorageFileOwner  *FileSystemLocalStorage
}

func (file *fileSystemLocalStorageFile) Read(buffer []byte) (int, error) {
	return file.fileSystemLocalStorageFileMemory.Read(buffer)
}

func (file *fileSystemLocalStorageFile) Write(buffer []byte) (int, error) {
	count, err := file.fileSystemLocalStorageFileMemory.Write(buffer)
	if count > 0 {
		file.fileSystemLocalStorageFileOwner.fileSystemLocalStorageSave()
	}
	return count, err
}

func (file *fileSystemLocalStorageFile) Seek(offset int64, whence int) (int64, error) {
	return file.fileSystemLocalStorageFileMemory.Seek(offset, whence)
}

func (file *fileSystemLocalStorageFile) Sync() error {
	return file.fileSystemLocalStorageFileMemory.Sync()
}

func (file *fileSystemLocalStorageFile) Close() error {
	return file.fileSystemLocalStorageFileMemory.Close()
}
