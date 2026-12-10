package sandbox

import (
	"fmt"
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-hostpath"
)

// FileSystemPathText is a program path that PathClean has checked: relative,
// slash separated and inside the virtual root. The name of a directory entry
// is a path of one part.
type FileSystemPathText string

// FileSystemBackingName is a backing that cx --file-system takes.
type FileSystemBackingName string

// FileSystemLogName is what the file log prints for a backing, the host
// directory of the OS backing and the backing name of the others.
type FileSystemLogName string

// fileSystemCallName is the operation a failed call of a backing reports in
// its fs.PathError, spelled as the os package spells it.
type fileSystemCallName string

// The operations of fs.PathError that the backings report.
const (
	fileSystemCallOpen            fileSystemCallName = "openat"
	fileSystemCallRemove          fileSystemCallName = "removeat"
	fileSystemCallDirectoryCreate fileSystemCallName = "mkdirat"
	fileSystemCallDirectoryRead   fileSystemCallName = "readdirent"
	fileSystemCallRead            fileSystemCallName = "read"
	fileSystemCallWrite           fileSystemCallName = "write"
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
	FileSystemName() FileSystemLogName
	// FileSystemFileOpen opens programPath with the os.OpenFile flag, O_RDONLY,
	// O_RDWR|O_CREATE|O_TRUNC or O_RDWR|O_CREATE.
	FileSystemFileOpen(programPath FileSystemPathText, flag int) (filetable.File, error)
	// FileSystemFileRemove removes the file or empty directory programPath.
	FileSystemFileRemove(programPath FileSystemPathText) error
	// FileSystemDirectoryTreeCreate creates the directory programPath and every
	// missing directory above it, as os.MkdirAll does.
	FileSystemDirectoryTreeCreate(programPath FileSystemPathText) error
	// FileSystemDirectoryTreeRemove removes programPath and everything below
	// it, as os.RemoveAll does. A path that does not exist is no failure.
	FileSystemDirectoryTreeRemove(programPath FileSystemPathText) error
	// FileSystemDirectoryEntriesRead returns the entries of the directory
	// programPath in any order. DirectoryList sorts them.
	FileSystemDirectoryEntriesRead(programPath FileSystemPathText) ([]FileSystemEntry, error)
	// FileSystemWorkingDirectoryRead returns what os.GetWorkingDirectory
	// gives, the host directory for the OS backing.
	FileSystemWorkingDirectoryRead() string
}

// FileSystemEntry is one entry of a directory, its name and whether it is a
// directory. It holds no size, mode or time, so no backing leaks them.
type FileSystemEntry struct {
	FileSystemEntryName      FileSystemPathText
	FileSystemEntryDirectory bool
}

// The names cx --file-system takes: the OS backing, the ram disk and, under
// js/wasm only, the ram disk kept in the localStorage of the js host.
const (
	FileSystemBackingOs           FileSystemBackingName = "os"
	FileSystemBackingMemory       FileSystemBackingName = "memory"
	FileSystemBackingLocalStorage FileSystemBackingName = "localstorage"
)

// FileSystemOpen returns the backing a host names, FileSystemBackingOs with
// the host directory sandboxRoot as its root, FileSystemBackingMemory, or
// FileSystemBackingDefault for "". It is how cx and the cores pick one.
func FileSystemOpen(backing FileSystemBackingName, sandboxRoot hostpath.SandboxRoot) (FileSystem, *FileError) {
	if backing == "" {
		backing = FileSystemBackingDefault
	}
	switch backing {
	case FileSystemBackingOs:
		fileSystem, fileError := FileSystemOsOpen(sandboxRoot)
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
		FileErrorText:      FileErrorReportText(fmt.Sprintf("unknown file system %q, the file systems are %s, %s and %s", backing, FileSystemBackingOs, FileSystemBackingMemory, FileSystemBackingLocalStorage)),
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

// FileSystemOsOpen opens the host directory sandboxRoot as the OS backing.
func FileSystemOsOpen(sandboxRoot hostpath.SandboxRoot) (*FileSystemOs, *FileError) {
	root, err := rootDirectoryOpen(sandboxRoot.Text())
	if err != nil {
		return nil, fileErrorFromFileSystemError(FileOperationSandboxRootOpen, []byte(sandboxRoot.Text()), err)
	}
	return &FileSystemOs{fileSystemOsRoot: root}, nil
}

// FileSystemName is the host directory, which only the file log prints.
func (fileSystem *FileSystemOs) FileSystemName() FileSystemLogName {
	return FileSystemLogName(fileSystem.fileSystemOsRoot.Name())
}

// FileSystemFileOpen opens programPath in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileOpen(programPath FileSystemPathText, flag int) (filetable.File, error) {
	file, err := rootFileOpen(fileSystem.fileSystemOsRoot, programPath, flag, 0o666)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// FileSystemFileRemove removes programPath in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileRemove(programPath FileSystemPathText) error {
	return fileSystem.fileSystemOsRoot.Remove(string(programPath))
}

// FileSystemDirectoryTreeCreate creates the directory programPath in the root.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeCreate(programPath FileSystemPathText) error {
	return rootDirectoryTreeCreate(fileSystem.fileSystemOsRoot, programPath)
}

// FileSystemDirectoryTreeRemove removes programPath in the root and everything
// below.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeRemove(programPath FileSystemPathText) error {
	return rootDirectoryTreeRemove(fileSystem.fileSystemOsRoot, programPath)
}

// FileSystemDirectoryEntriesRead returns the entries of the directory
// programPath.
func (fileSystem *FileSystemOs) FileSystemDirectoryEntriesRead(programPath FileSystemPathText) ([]FileSystemEntry, error) {
	entries, err := rootDirectoryEntriesRead(fileSystem.fileSystemOsRoot, programPath)
	if err != nil {
		return nil, err
	}
	fileSystemEntries := make([]FileSystemEntry, len(entries))
	for i, entry := range entries {
		fileSystemEntries[i] = FileSystemEntry{FileSystemEntryName: FileSystemPathText(entry.Name()), FileSystemEntryDirectory: entry.IsDir()}
	}
	return fileSystemEntries, nil
}

// FileSystemWorkingDirectoryRead returns the working directory of cx.
func (fileSystem *FileSystemOs) FileSystemWorkingDirectoryRead() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}
