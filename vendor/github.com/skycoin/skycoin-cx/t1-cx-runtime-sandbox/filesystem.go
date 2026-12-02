package sandbox

import (
	"fmt"
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
)

// FileSystem is the backing every file opcode reaches its files through, the
// one interception point of the sandbox (decision D170). The host, cx or an
// embedder, picks the backing before the run and sets it as
// ast.CXProgram.ProgramFileSystem; a CX program never picks it. Every name
// is a program path that PathClean has already checked: relative, '/'
// separated and inside the virtual root. Every backing gives the same
// results for the same calls, so a program is deterministic on all of them.
type FileSystem interface {
	// FileSystemName names the backing for the file log, never a host path.
	FileSystemName() string
	// FileSystemFileOpen opens name with the os.OpenFile flag, O_RDONLY,
	// O_RDWR|O_CREATE|O_TRUNC or O_RDWR|O_CREATE.
	FileSystemFileOpen(name string, flag int) (filetable.File, error)
	// FileSystemFileRemove removes the file or empty directory name.
	FileSystemFileRemove(name string) error
	// FileSystemDirectoryTreeCreate creates the directory name and every
	// missing directory above it, as os.MkdirAll does.
	FileSystemDirectoryTreeCreate(name string) error
	// FileSystemDirectoryTreeRemove removes name and everything below it, as
	// os.RemoveAll does. A name that does not exist is no failure.
	FileSystemDirectoryTreeRemove(name string) error
	// FileSystemDirectoryEntriesRead returns the entries of the directory
	// name in any order. DirectoryList sorts them.
	FileSystemDirectoryEntriesRead(name string) ([]FileSystemEntry, error)
	// FileSystemWorkingDirectoryRead returns what os.GetWorkingDirectory
	// gives, the host directory for the OS backing.
	FileSystemWorkingDirectoryRead() string
}

// FileSystemEntry is one entry of a directory, its name and whether it is a
// directory. It holds no size, mode or time, so no backing leaks them.
type FileSystemEntry struct {
	FileSystemEntryName      string
	FileSystemEntryDirectory bool
}

// The names cx --file-system takes: the OS backing, the ram disk and, under
// js/wasm only, the ram disk kept in the localStorage of the js host.
const (
	FileSystemBackingOs           = "os"
	FileSystemBackingMemory       = "memory"
	FileSystemBackingLocalStorage = "localstorage"
)

// FileSystemOpen returns the backing a host names, FileSystemBackingOs with
// the host directory dir as its root, FileSystemBackingMemory, or
// FileSystemBackingDefault for "". It is how cx and the cores pick one.
func FileSystemOpen(backing string, dir string) (FileSystem, *FileError) {
	if backing == "" {
		backing = FileSystemBackingDefault
	}
	switch backing {
	case FileSystemBackingOs:
		fileSystem, fileError := FileSystemOsOpen(dir)
		if fileError != nil {
			return nil, fileError
		}
		return fileSystem, nil
	case FileSystemBackingMemory:
		return FileSystemMemoryMake(), nil
	case FileSystemBackingLocalStorage:
		return fileSystemLocalStorageOpen()
	}
	return nil, &FileError{
		FileErrorCode:      FileErrorCodeSandboxRootMissing,
		FileErrorOperation: FileOperationSandboxRootOpen,
		FileErrorMessage:   fmt.Sprintf("unknown file system %q, the file systems are %s, %s and %s", backing, FileSystemBackingOs, FileSystemBackingMemory, FileSystemBackingLocalStorage),
	}
}

// FileSystemClose releases what fileSystem holds, the root directory of the
// OS backing.
func FileSystemClose(fileSystem FileSystem) error {
	if osBacking, found := fileSystem.(*FileSystemOs); found {
		return osBacking.fileSystemOsRoot.Close()
	}
	return nil
}

// FileSystemOs is the OS backing, a directory of the host file system that
// every program path resolves in.
type FileSystemOs struct {
	fileSystemOsRoot *Root
}

// FileSystemOsOpen opens the host directory dir as the OS backing. An empty
// dir means ".".
func FileSystemOsOpen(dir string) (*FileSystemOs, *FileError) {
	if dir == "" {
		dir = "."
	}
	root, err := rootDirectoryOpen(dir)
	if err != nil {
		return nil, fileErrorFromFileSystemError(FileOperationSandboxRootOpen, []byte(dir), err)
	}
	return &FileSystemOs{fileSystemOsRoot: root}, nil
}

// FileSystemName is the host directory, which only the file log prints.
func (fileSystem *FileSystemOs) FileSystemName() string {
	return fileSystem.fileSystemOsRoot.Name()
}

// FileSystemFileOpen opens name in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileOpen(name string, flag int) (filetable.File, error) {
	file, err := rootFileOpen(fileSystem.fileSystemOsRoot, name, flag, 0o666)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// FileSystemFileRemove removes name in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileRemove(name string) error {
	return fileSystem.fileSystemOsRoot.Remove(name)
}

// FileSystemDirectoryTreeCreate creates the directory name in the root.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeCreate(name string) error {
	return rootDirectoryTreeCreate(fileSystem.fileSystemOsRoot, name)
}

// FileSystemDirectoryTreeRemove removes name in the root and everything below.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeRemove(name string) error {
	return rootDirectoryTreeRemove(fileSystem.fileSystemOsRoot, name)
}

// FileSystemDirectoryEntriesRead returns the entries of the directory name.
func (fileSystem *FileSystemOs) FileSystemDirectoryEntriesRead(name string) ([]FileSystemEntry, error) {
	entries, err := rootDirectoryEntriesRead(fileSystem.fileSystemOsRoot, name)
	if err != nil {
		return nil, err
	}
	result := make([]FileSystemEntry, len(entries))
	for i, entry := range entries {
		result[i] = FileSystemEntry{FileSystemEntryName: entry.Name(), FileSystemEntryDirectory: entry.IsDir()}
	}
	return result, nil
}

// FileSystemWorkingDirectoryRead returns the working directory of cx.
func (fileSystem *FileSystemOs) FileSystemWorkingDirectoryRead() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}
