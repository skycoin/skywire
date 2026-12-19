package sandbox

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-library-filetable"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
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
