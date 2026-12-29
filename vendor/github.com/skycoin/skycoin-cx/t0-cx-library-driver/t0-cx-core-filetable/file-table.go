// Package filetable holds the open files of the file library by file index,
// the i32 handle of a CX program, which the old loop and the vm both use
// (decision D119). It uses only the standard library.
package filetable

// FileTable is the open files of one program run. Programs that run at the
// same time each have their own, so an index names a file of its program
// only. The zero value holds no files.
type FileTable struct {
	fileTableFiles       []File
	fileTableIndexesFree []int32
}

// FileGet returns the open file of fileIndex, nil for an index that is not
// open and for a nil table.
func (table *FileTable) FileGet(fileIndex int32) File {
	if table != nil && fileIndex >= 0 && fileIndex < int32(len(table.fileTableFiles)) {
		return table.fileTableFiles[fileIndex]
	}
	return nil
}

// FileIndexTake gives file the lowest freed file index, or a new one.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (table *FileTable) FileIndexTake(file File) int32 {
	var fileIndex int32
	if count := len(table.fileTableIndexesFree); count > 0 {
		fileIndex = table.fileTableIndexesFree[count-1]
		table.fileTableIndexesFree = table.fileTableIndexesFree[:count-1]
	} else {
		fileIndex = int32(len(table.fileTableFiles))
		table.fileTableFiles = append(table.fileTableFiles, nil)
	}
	table.fileTableFiles[fileIndex] = file
	return fileIndex
}

// FileClose closes the file of fileIndex and frees the index. It
// returns false for an index that is not open or a failed close.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (table *FileTable) FileClose(fileIndex int32) bool {
	file := table.FileGet(fileIndex)
	if file == nil {
		return false
	}
	closed := file.Close() == nil
	table.fileTableFiles[fileIndex] = nil
	table.fileTableIndexesFree = append(table.fileTableIndexesFree, fileIndex)
	return closed
}

// FileTableClose closes every file the program left open and empties the
// table, at the end of a run.
func (table *FileTable) FileTableClose() {
	for fileIndex := range table.fileTableFiles {
		table.FileClose(int32(fileIndex))
	}
	*table = FileTable{}
}

// FileSeek moves the file of fileIndex to offset from whence and returns
// the new offset, -1 for an index that is not open or a failed seek.
func (table *FileTable) FileSeek(fileIndex int32, offset int64, whence int32) int64 {
	file := table.FileGet(fileIndex)
	if file == nil {
		return -1
	}
	position, err := file.Seek(offset, int(whence))
	if err != nil {
		return -1
	}
	return position
}
