// Package filetable holds the open files of the file library by file index,
// the i32 handle of a CX program, which the old loop and the vm both use
// (decision D119). It uses only the standard library.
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

// VIOLATION: state outside State. Owner: t0-cx-library-filetable; moves to OsFileMng in phase 1.
var fileTable []File

// VIOLATION: state outside State. Owner: t0-cx-library-filetable; moves to OsFileMng in phase 1.
var fileIndexesFree []int32

// FileGet returns the open file of fileIndex, nil for an index that is not
// open.
func FileGet(fileIndex int32) File {
	if fileIndex >= 0 && fileIndex < int32(len(fileTable)) && fileTable[fileIndex] != nil {
		return fileTable[fileIndex]
	}
	return nil
}

// FileIndexTake gives file the lowest freed file index, or a new one.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileIndexTake(file File) int32 {
	var fileIndex int32
	if count := len(fileIndexesFree); count > 0 {
		fileIndex = fileIndexesFree[count-1]
		fileIndexesFree = fileIndexesFree[:count-1]
	} else {
		fileIndex = int32(len(fileTable))
		fileTable = append(fileTable, nil)
	}
	fileTable[fileIndex] = file
	return fileIndex
}

// FileClose closes the file of fileIndex and frees the index. It
// returns false for an index that is not open or a failed close.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileClose(fileIndex int32) bool {
	file := FileGet(fileIndex)
	if file == nil {
		return false
	}
	closed := file.Close() == nil
	fileTable[fileIndex] = nil
	fileIndexesFree = append(fileIndexesFree, fileIndex)
	return closed
}

// FileSync commits the writes of the file of fileIndex to stable storage
// and returns false for an index that is not open or a failed sync.
func FileSync(fileIndex int32) bool {
	file := FileGet(fileIndex)
	return file != nil && file.Sync() == nil
}

// FileSeek moves the file of fileIndex to offset from whence and returns
// the new offset, -1 for an index that is not open or a failed seek.
func FileSeek(fileIndex int32, offset int64, whence int32) int64 {
	file := FileGet(fileIndex)
	if file == nil {
		return -1
	}
	position, err := file.Seek(offset, int(whence))
	if err != nil {
		return -1
	}
	return position
}
