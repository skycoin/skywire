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
	fileSystemMemoryNodes map[string]*fileSystemMemoryNode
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
	return &FileSystemMemory{fileSystemMemoryNodes: map[string]*fileSystemMemoryNode{".": {fileSystemMemoryNodeDirectory: true}}}
}

// FileSystemName names the ram disk.
func (fileSystem *FileSystemMemory) FileSystemName() string {
	return "memory"
}

// fileSystemMemoryParentCheck returns the error the OS gives when the
// directory that would hold name is missing or is a file.
func (fileSystem *FileSystemMemory) fileSystemMemoryParentCheck(operation string, name string) error {
	parent, found := fileSystem.fileSystemMemoryNodes[path.Dir(name)]
	switch {
	case !found:
		return &fs.PathError{Op: operation, Path: name, Err: fs.ErrNotExist}
	case !parent.fileSystemMemoryNodeDirectory:
		return &fs.PathError{Op: operation, Path: name, Err: errFileSystemMemoryNotDirectory}
	}
	return nil
}

// FileSystemFileOpen opens name with flag, creating and truncating as
// os.OpenFile does.
func (fileSystem *FileSystemMemory) FileSystemFileOpen(name string, flag int) (filetable.File, error) {
	node, found := fileSystem.fileSystemMemoryNodes[name]
	if !found {
		if flag&os.O_CREATE == 0 {
			return nil, &fs.PathError{Op: "openat", Path: name, Err: fs.ErrNotExist}
		}
		if err := fileSystem.fileSystemMemoryParentCheck("openat", name); err != nil {
			return nil, err
		}
		node = &fileSystemMemoryNode{}
		fileSystem.fileSystemMemoryNodes[strings.Clone(name)] = node
	}
	writable := flag&(os.O_WRONLY|os.O_RDWR) != 0
	if node.fileSystemMemoryNodeDirectory && writable {
		return nil, &fs.PathError{Op: "openat", Path: name, Err: errFileSystemMemoryDirectory}
	}
	if flag&os.O_TRUNC != 0 && writable {
		node.fileSystemMemoryNodeContent = node.fileSystemMemoryNodeContent[:0]
	}
	return &fileSystemMemoryFile{fileSystemMemoryFileNode: node, fileSystemMemoryFileName: strings.Clone(name), fileSystemMemoryFileWritable: writable}, nil
}

// FileSystemFileRemove removes the file or empty directory name.
func (fileSystem *FileSystemMemory) FileSystemFileRemove(name string) error {
	node, found := fileSystem.fileSystemMemoryNodes[name]
	if !found {
		return &fs.PathError{Op: "removeat", Path: name, Err: fs.ErrNotExist}
	}
	if node.fileSystemMemoryNodeDirectory && fileSystem.fileSystemMemoryChildAny(name) {
		return &fs.PathError{Op: "removeat", Path: name, Err: errFileSystemMemoryDirectoryNotEmpty}
	}
	delete(fileSystem.fileSystemMemoryNodes, name)
	return nil
}

// fileSystemMemoryChildAny reports whether the directory name holds an entry.
func (fileSystem *FileSystemMemory) fileSystemMemoryChildAny(name string) bool {
	for key := range fileSystem.fileSystemMemoryNodes {
		if key != "." && path.Dir(key) == name {
			return true
		}
	}
	return false
}

// FileSystemDirectoryTreeCreate creates name and the missing directories
// above it. An existing directory is no failure, an existing file is.
func (fileSystem *FileSystemMemory) FileSystemDirectoryTreeCreate(name string) error {
	if node, found := fileSystem.fileSystemMemoryNodes[name]; found {
		if node.fileSystemMemoryNodeDirectory {
			return nil
		}
		return &fs.PathError{Op: "mkdirat", Path: name, Err: errFileSystemMemoryNotDirectory}
	}
	if parent := path.Dir(name); parent != name {
		if err := fileSystem.FileSystemDirectoryTreeCreate(parent); err != nil {
			return err
		}
	}
	fileSystem.fileSystemMemoryNodes[strings.Clone(name)] = &fileSystemMemoryNode{fileSystemMemoryNodeDirectory: true}
	return nil
}

// FileSystemDirectoryTreeRemove removes name and everything below it.
func (fileSystem *FileSystemMemory) FileSystemDirectoryTreeRemove(name string) error {
	if _, found := fileSystem.fileSystemMemoryNodes[name]; !found {
		if err := fileSystem.fileSystemMemoryParentCheck("removeat", name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	prefix := name + "/"
	for key := range fileSystem.fileSystemMemoryNodes {
		if key == name || strings.HasPrefix(key, prefix) {
			delete(fileSystem.fileSystemMemoryNodes, key)
		}
	}
	return nil
}

// FileSystemDirectoryEntriesRead returns the entries of the directory name.
func (fileSystem *FileSystemMemory) FileSystemDirectoryEntriesRead(name string) ([]FileSystemEntry, error) {
	node, found := fileSystem.fileSystemMemoryNodes[name]
	switch {
	case !found:
		return nil, &fs.PathError{Op: "openat", Path: name, Err: fs.ErrNotExist}
	case !node.fileSystemMemoryNodeDirectory:
		return nil, &fs.PathError{Op: "readdirent", Path: name, Err: errFileSystemMemoryNotDirectory}
	}
	var entries []FileSystemEntry
	for key, child := range fileSystem.fileSystemMemoryNodes {
		if key != "." && path.Dir(key) == name {
			entries = append(entries, FileSystemEntry{FileSystemEntryName: path.Base(key), FileSystemEntryDirectory: child.fileSystemMemoryNodeDirectory})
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
	fileSystemMemoryFileName     string
	fileSystemMemoryFilePosition int64
	fileSystemMemoryFileWritable bool
	fileSystemMemoryFileClosed   bool
}

// fileSystemMemoryFileCheck returns the error of a call on a closed file or a
// directory, as the OS gives it.
func (file *fileSystemMemoryFile) fileSystemMemoryFileCheck(operation string) error {
	switch {
	case file.fileSystemMemoryFileClosed:
		return &fs.PathError{Op: operation, Path: file.fileSystemMemoryFileName, Err: fs.ErrClosed}
	case file.fileSystemMemoryFileNode.fileSystemMemoryNodeDirectory:
		return &fs.PathError{Op: operation, Path: file.fileSystemMemoryFileName, Err: errFileSystemMemoryDirectory}
	}
	return nil
}

// Read reads from the position, io.EOF at the end.
func (file *fileSystemMemoryFile) Read(buffer []byte) (int, error) {
	if err := file.fileSystemMemoryFileCheck("read"); err != nil {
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
	if err := file.fileSystemMemoryFileCheck("write"); err != nil {
		return 0, err
	}
	if !file.fileSystemMemoryFileWritable {
		return 0, &fs.PathError{Op: "write", Path: file.fileSystemMemoryFileName, Err: errFileSystemMemoryReadOnly}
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
		return 0, &fs.PathError{Op: "seek", Path: file.fileSystemMemoryFileName, Err: fs.ErrClosed}
	}
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = file.fileSystemMemoryFilePosition
	case io.SeekEnd:
		base = int64(len(file.fileSystemMemoryFileNode.fileSystemMemoryNodeContent))
	default:
		return 0, &fs.PathError{Op: "seek", Path: file.fileSystemMemoryFileName, Err: errFileSystemMemoryOffsetInvalid}
	}
	if base+offset < 0 {
		return 0, &fs.PathError{Op: "seek", Path: file.fileSystemMemoryFileName, Err: errFileSystemMemoryOffsetInvalid}
	}
	file.fileSystemMemoryFilePosition = base + offset
	return file.fileSystemMemoryFilePosition, nil
}

// Sync does nothing, the ram disk has no storage to commit to.
func (file *fileSystemMemoryFile) Sync() error {
	if file.fileSystemMemoryFileClosed {
		return &fs.PathError{Op: "sync", Path: file.fileSystemMemoryFileName, Err: fs.ErrClosed}
	}
	return nil
}

// Close closes the file. The content stays on the ram disk.
func (file *fileSystemMemoryFile) Close() error {
	if file.fileSystemMemoryFileClosed {
		return &fs.PathError{Op: "close", Path: file.fileSystemMemoryFileName, Err: fs.ErrClosed}
	}
	file.fileSystemMemoryFileClosed = true
	return nil
}
