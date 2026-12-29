package sandbox

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
)

// FileSystemMemory is the ram disk backing, a tree of files and directories
// in memory that starts empty and ends with the run. It needs no operating
// system, so it serves js/wasm and devices, and it gives the same results as
// the OS backing for every file opcode.
type FileSystemMemory struct {
	// fileSystemMemoryLock guards the nodes and their content, as a host may
	// give one ram disk to programs that run at the same time.
	fileSystemMemoryLock  sync.Mutex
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
// VIOLATION HOST-012: F, takes the open flags of the host, whose numbers differ by system.
// cx-host-abi.file_open-write replaces it.
func (fileSystem *FileSystemMemory) FileSystemFileOpen(programPath FileSystemPathText, flag int) (filetable.File, error) {
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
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
	return &fileSystemMemoryFile{fileSystemMemoryFileOwner: fileSystem, fileSystemMemoryFileNode: node, fileSystemMemoryFileName: FileSystemPathText(strings.Clone(string(programPath))), fileSystemMemoryFileWritable: writable}, nil
}

// FileSystemFileRemove removes the file or empty directory programPath.
func (fileSystem *FileSystemMemory) FileSystemFileRemove(programPath FileSystemPathText) error {
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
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
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
	return fileSystem.fileSystemMemoryDirectoryTreeCreate(programPath)
}

// fileSystemMemoryDirectoryTreeCreate is FileSystemDirectoryTreeCreate for a
// caller that holds fileSystemMemoryLock.
func (fileSystem *FileSystemMemory) fileSystemMemoryDirectoryTreeCreate(programPath FileSystemPathText) error {
	if node, found := fileSystem.fileSystemMemoryNodes[programPath]; found {
		if node.fileSystemMemoryNodeDirectory {
			return nil
		}
		return &fs.PathError{Op: string(fileSystemCallDirectoryCreate), Path: string(programPath), Err: errFileSystemMemoryNotDirectory}
	}
	if parent := programPath.fileSystemPathParent(); parent != programPath {
		if err := fileSystem.fileSystemMemoryDirectoryTreeCreate(parent); err != nil {
			return err
		}
	}
	fileSystem.fileSystemMemoryNodes[FileSystemPathText(strings.Clone(string(programPath)))] = &fileSystemMemoryNode{fileSystemMemoryNodeDirectory: true}
	return nil
}

// FileSystemDirectoryTreeRemove removes programPath and everything below it.
func (fileSystem *FileSystemMemory) FileSystemDirectoryTreeRemove(programPath FileSystemPathText) error {
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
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
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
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

// fileSystemPathParent returns the directory that holds programPath, "."
// for a path of one part.
func (programPath FileSystemPathText) fileSystemPathParent() FileSystemPathText {
	return FileSystemPathText(path.Dir(string(programPath)))
}

// fileSystemPathBase returns the last part of programPath.
func (programPath FileSystemPathText) fileSystemPathBase() FileSystemPathText {
	return FileSystemPathText(path.Base(string(programPath)))
}

// FileSystemMemoryEntryWrite makes programPath a directory, or a file that
// holds content, for a backing that loads its files into a ram disk.
func (fileSystem *FileSystemMemory) FileSystemMemoryEntryWrite(programPath FileSystemPathText, directory bool, content []byte) {
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
	fileSystem.fileSystemMemoryNodes[programPath] = &fileSystemMemoryNode{fileSystemMemoryNodeDirectory: directory, fileSystemMemoryNodeContent: content}
}

// FileSystemMemoryEntriesVisit calls visit for every directory and file but
// the root, in no order. The content is only valid during the call.
func (fileSystem *FileSystemMemory) FileSystemMemoryEntriesVisit(visit func(programPath FileSystemPathText, directory bool, content []byte)) {
	fileSystem.fileSystemMemoryLock.Lock()
	defer fileSystem.fileSystemMemoryLock.Unlock()
	for programPath, node := range fileSystem.fileSystemMemoryNodes {
		if programPath != "." {
			visit(programPath, node.fileSystemMemoryNodeDirectory, node.fileSystemMemoryNodeContent)
		}
	}
}
