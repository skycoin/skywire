package sandbox

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
)

// FileSystemMemory is the ram disk backing, a tree of files and directories
// in memory that starts empty and ends with the run. It needs no operating
// system, so it serves js/wasm and devices, and it gives the same results as
// the OS backing for every file opcode.
type FileSystemMemory struct {
	fileSystemMemoryNodes map[FileSystemPathText]*fileSystemMemoryNode
}

// The failures of the ram disk other than fs.ErrNotExist and fs.ErrClosed.
// They are its own values, not syscall errors, whose meaning differs by host
// (Windows reports syscall.ENOTDIR as not found), so the ram disk fails the
// same way on every host.
var (
	errFileSystemMemoryNotDirectory      = errors.New("not a directory")
	errFileSystemMemoryDirectory         = errors.New("is a directory")
	errFileSystemMemoryDirectoryNotEmpty = errors.New("directory not empty")
	errFileSystemMemoryReadOnly          = errors.New("file not opened for writing")
	errFileSystemMemoryOffsetInvalid     = errors.New("invalid offset")
)

// fileSystemMemoryNode is a file or a directory of the ram disk.
type fileSystemMemoryNode struct {
	fileSystemMemoryNodeDirectory bool
	fileSystemMemoryNodeContent   []byte
}

// FileSystemMemoryMake returns an empty ram disk, its root directory only.
func FileSystemMemoryMake() *FileSystemMemory {
	return &FileSystemMemory{fileSystemMemoryNodes: map[FileSystemPathText]*fileSystemMemoryNode{".": {fileSystemMemoryNodeDirectory: true}}}
}

// FileSystemName names the ram disk.
func (fileSystem *FileSystemMemory) FileSystemName() FileSystemLogName {
	return "memory"
}

// fileSystemMemoryParentCheck returns the error the OS gives when the
// directory that would hold programPath is missing or is a file.
func (fileSystem *FileSystemMemory) fileSystemMemoryParentCheck(operation fileSystemCallName, programPath FileSystemPathText) error {
	parent, found := fileSystem.fileSystemMemoryNodes[programPath.fileSystemPathParent()]
	switch {
	case !found:
		return &fs.PathError{Op: string(operation), Path: string(programPath), Err: fs.ErrNotExist}
	case !parent.fileSystemMemoryNodeDirectory:
		return &fs.PathError{Op: string(operation), Path: string(programPath), Err: errFileSystemMemoryNotDirectory}
	}
	return nil
}

// FileSystemFileOpen opens programPath with flag, creating and truncating as
// os.OpenFile does.
func (fileSystem *FileSystemMemory) FileSystemFileOpen(programPath FileSystemPathText, flag int) (filetable.File, error) {
	node, found := fileSystem.fileSystemMemoryNodes[programPath]
	if !found {
		if flag&os.O_CREATE == 0 {
			return nil, &fs.PathError{Op: string(fileSystemCallOpen), Path: string(programPath), Err: fs.ErrNotExist}
		}
		if err := fileSystem.fileSystemMemoryParentCheck(fileSystemCallOpen, programPath); err != nil {
			return nil, err
		}
		node = &fileSystemMemoryNode{}
		fileSystem.fileSystemMemoryNodes[FileSystemPathText(strings.Clone(string(programPath)))] = node
	}
	writable := flag&(os.O_WRONLY|os.O_RDWR) != 0
	if node.fileSystemMemoryNodeDirectory && writable {
		return nil, &fs.PathError{Op: string(fileSystemCallOpen), Path: string(programPath), Err: errFileSystemMemoryDirectory}
	}
	if flag&os.O_TRUNC != 0 && writable {
		node.fileSystemMemoryNodeContent = node.fileSystemMemoryNodeContent[:0]
	}
	return &fileSystemMemoryFile{fileSystemMemoryFileNode: node, fileSystemMemoryFileName: FileSystemPathText(strings.Clone(string(programPath))), fileSystemMemoryFileWritable: writable}, nil
}

// FileSystemFileRemove removes the file or empty directory programPath.
func (fileSystem *FileSystemMemory) FileSystemFileRemove(programPath FileSystemPathText) error {
	node, found := fileSystem.fileSystemMemoryNodes[programPath]
	if !found {
		return &fs.PathError{Op: string(fileSystemCallRemove), Path: string(programPath), Err: fs.ErrNotExist}
	}
	if node.fileSystemMemoryNodeDirectory && fileSystem.fileSystemMemoryChildAny(programPath) {
		return &fs.PathError{Op: string(fileSystemCallRemove), Path: string(programPath), Err: errFileSystemMemoryDirectoryNotEmpty}
	}
	delete(fileSystem.fileSystemMemoryNodes, programPath)
	return nil
}

// fileSystemMemoryChildAny reports whether the directory programPath holds an entry.
func (fileSystem *FileSystemMemory) fileSystemMemoryChildAny(programPath FileSystemPathText) bool {
	for key := range fileSystem.fileSystemMemoryNodes {
		if key != "." && key.fileSystemPathParent() == programPath {
			return true
		}
	}
	return false
}

// FileSystemDirectoryTreeCreate creates programPath and the missing directories
// above it. An existing directory is no failure, an existing file is.
func (fileSystem *FileSystemMemory) FileSystemDirectoryTreeCreate(programPath FileSystemPathText) error {
	if node, found := fileSystem.fileSystemMemoryNodes[programPath]; found {
		if node.fileSystemMemoryNodeDirectory {
			return nil
		}
		return &fs.PathError{Op: string(fileSystemCallDirectoryCreate), Path: string(programPath), Err: errFileSystemMemoryNotDirectory}
	}
	if parent := programPath.fileSystemPathParent(); parent != programPath {
		if err := fileSystem.FileSystemDirectoryTreeCreate(parent); err != nil {
			return err
		}
	}
	fileSystem.fileSystemMemoryNodes[FileSystemPathText(strings.Clone(string(programPath)))] = &fileSystemMemoryNode{fileSystemMemoryNodeDirectory: true}
	return nil
}

// FileSystemDirectoryTreeRemove removes programPath and everything below it.
func (fileSystem *FileSystemMemory) FileSystemDirectoryTreeRemove(programPath FileSystemPathText) error {
	if _, found := fileSystem.fileSystemMemoryNodes[programPath]; !found {
		if err := fileSystem.fileSystemMemoryParentCheck(fileSystemCallRemove, programPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	prefix := programPath + "/"
	for key := range fileSystem.fileSystemMemoryNodes {
		if key == programPath || strings.HasPrefix(string(key), string(prefix)) {
			delete(fileSystem.fileSystemMemoryNodes, key)
		}
	}
	return nil
}

// FileSystemDirectoryEntriesRead returns the entries of the directory programPath.
func (fileSystem *FileSystemMemory) FileSystemDirectoryEntriesRead(programPath FileSystemPathText) ([]FileSystemEntry, error) {
	node, found := fileSystem.fileSystemMemoryNodes[programPath]
	switch {
	case !found:
		return nil, &fs.PathError{Op: string(fileSystemCallOpen), Path: string(programPath), Err: fs.ErrNotExist}
	case !node.fileSystemMemoryNodeDirectory:
		return nil, &fs.PathError{Op: string(fileSystemCallDirectoryRead), Path: string(programPath), Err: errFileSystemMemoryNotDirectory}
	}
	var entries []FileSystemEntry
	for key, child := range fileSystem.fileSystemMemoryNodes {
		if key != "." && key.fileSystemPathParent() == programPath {
			entries = append(entries, FileSystemEntry{FileSystemEntryName: key.fileSystemPathBase(), FileSystemEntryDirectory: child.fileSystemMemoryNodeDirectory})
		}
	}
	return entries, nil
}

// FileSystemWorkingDirectoryRead returns "", the ram disk has no host
// directory.
func (fileSystem *FileSystemMemory) FileSystemWorkingDirectoryRead() string {
	return ""
}

// fileSystemMemoryFile is an open file of the ram disk.
type fileSystemMemoryFile struct {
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

// fileSystemPathParent returns the directory that holds programPath, "."
// for a path of one part.
func (programPath FileSystemPathText) fileSystemPathParent() FileSystemPathText {
	return FileSystemPathText(path.Dir(string(programPath)))
}

// fileSystemPathBase returns the last part of programPath.
func (programPath FileSystemPathText) fileSystemPathBase() FileSystemPathText {
	return FileSystemPathText(path.Base(string(programPath)))
}
