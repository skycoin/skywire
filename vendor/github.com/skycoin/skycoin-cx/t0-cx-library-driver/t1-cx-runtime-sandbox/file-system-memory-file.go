package sandbox

import (
	"io"
	"io/fs"
)

// fileSystemMemoryFile is an open file of the ram disk.
type fileSystemMemoryFile struct {
	fileSystemMemoryFileOwner    *FileSystemMemory
	fileSystemMemoryFileNode     *fileSystemMemoryNode
	fileSystemMemoryFileName     FileSystemPathText
	fileSystemMemoryFilePosition int64
	fileSystemMemoryFileWritable bool
	fileSystemMemoryFileClosed   bool
}

// fileSystemMemoryFileCheck returns the error of a call on a closed file or a
// directory, as the OS gives it.
func (file *fileSystemMemoryFile) fileSystemMemoryFileCheck(operation fileSystemCallName) error {
	switch {
	case file.fileSystemMemoryFileClosed:
		return &fs.PathError{Op: string(operation), Path: string(file.fileSystemMemoryFileName), Err: fs.ErrClosed}
	case file.fileSystemMemoryFileNode.fileSystemMemoryNodeDirectory:
		return &fs.PathError{Op: string(operation), Path: string(file.fileSystemMemoryFileName), Err: errFileSystemMemoryDirectory}
	}
	return nil
}

// Read reads from the position, io.EOF at the end.
func (file *fileSystemMemoryFile) Read(buffer []byte) (int, error) {
	file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Lock()
	defer file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Unlock()
	if err := file.fileSystemMemoryFileCheck(fileSystemCallRead); err != nil {
		return 0, err
	}
	content := file.fileSystemMemoryFileNode.fileSystemMemoryNodeContent
	if file.fileSystemMemoryFilePosition >= int64(len(content)) {
		if len(buffer) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	count := copy(buffer, content[file.fileSystemMemoryFilePosition:])
	file.fileSystemMemoryFilePosition += int64(count)
	return count, nil
}

// Write writes at the position, filling a gap past the end with zeros.
func (file *fileSystemMemoryFile) Write(buffer []byte) (int, error) {
	file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Lock()
	defer file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Unlock()
	if err := file.fileSystemMemoryFileCheck(fileSystemCallWrite); err != nil {
		return 0, err
	}
	if !file.fileSystemMemoryFileWritable {
		return 0, &fs.PathError{Op: "write", Path: string(file.fileSystemMemoryFileName), Err: errFileSystemMemoryReadOnly}
	}
	node := file.fileSystemMemoryFileNode
	end := file.fileSystemMemoryFilePosition + int64(len(buffer))
	if missing := end - int64(len(node.fileSystemMemoryNodeContent)); missing > 0 {
		node.fileSystemMemoryNodeContent = append(node.fileSystemMemoryNodeContent, make([]byte, missing)...)
	}
	copy(node.fileSystemMemoryNodeContent[file.fileSystemMemoryFilePosition:], buffer)
	file.fileSystemMemoryFilePosition = end
	return len(buffer), nil
}

// Seek moves the position as os.File.Seek does. A position before the start
// is refused.
func (file *fileSystemMemoryFile) Seek(offset int64, whence int) (int64, error) {
	file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Lock()
	defer file.fileSystemMemoryFileOwner.fileSystemMemoryLock.Unlock()
	if file.fileSystemMemoryFileClosed {
		return 0, &fs.PathError{Op: "seek", Path: string(file.fileSystemMemoryFileName), Err: fs.ErrClosed}
	}
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = file.fileSystemMemoryFilePosition
	case io.SeekEnd:
		base = int64(len(file.fileSystemMemoryFileNode.fileSystemMemoryNodeContent))
	default:
		return 0, &fs.PathError{Op: "seek", Path: string(file.fileSystemMemoryFileName), Err: errFileSystemMemoryOffsetInvalid}
	}
	if base+offset < 0 {
		return 0, &fs.PathError{Op: "seek", Path: string(file.fileSystemMemoryFileName), Err: errFileSystemMemoryOffsetInvalid}
	}
	file.fileSystemMemoryFilePosition = base + offset
	return file.fileSystemMemoryFilePosition, nil
}

// Sync does nothing, the ram disk has no storage to commit to.
func (file *fileSystemMemoryFile) Sync() error {
	if file.fileSystemMemoryFileClosed {
		return &fs.PathError{Op: "sync", Path: string(file.fileSystemMemoryFileName), Err: fs.ErrClosed}
	}
	return nil
}

// Close closes the file. The content stays on the ram disk.
func (file *fileSystemMemoryFile) Close() error {
	if file.fileSystemMemoryFileClosed {
		return &fs.PathError{Op: "close", Path: string(file.fileSystemMemoryFileName), Err: fs.ErrClosed}
	}
	file.fileSystemMemoryFileClosed = true
	return nil
}
