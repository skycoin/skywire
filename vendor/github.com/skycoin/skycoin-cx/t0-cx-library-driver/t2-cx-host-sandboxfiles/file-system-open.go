// Package sandboxfiles holds the backings of the sandbox that reach the
// computer, a directory of the operating system and the localStorage of a page.
package sandboxfiles

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// FileSystemOpen returns the backing a host names, FileSystemBackingOs with
// the host directory sandboxRoot as its root, FileSystemBackingMemory, or
// FileSystemBackingDefault for "". It is how cx and the cores pick one.
func FileSystemOpen(backing sandbox.FileSystemBackingName, sandboxRoot hostpath.SandboxRoot) (sandbox.FileSystem, *sandbox.FileError) {
	if backing == "" {
		backing = FileSystemBackingDefault
	}
	switch backing {
	case sandbox.FileSystemBackingOs:
		fileSystem, fileError := FileSystemOsOpen(sandboxRoot)
		if fileError != nil {
			return nil, fileError
		}
		return fileSystem, nil
	case sandbox.FileSystemBackingMemory:
		return sandbox.FileSystemMemoryMake(), nil
	case sandbox.FileSystemBackingLocalStorage:
		return fileSystemLocalStorageOpen()
	}
	return nil, &sandbox.FileError{
		FileErrorCode:      sandbox.FileErrorCodeSandboxRootMissing,
		FileErrorOperation: sandbox.FileOperationSandboxRootOpen,
		FileErrorText:      sandbox.FileErrorReportText(fmt.Sprintf("unknown file system %q, the file systems are %s, %s and %s", backing, sandbox.FileSystemBackingOs, sandbox.FileSystemBackingMemory, sandbox.FileSystemBackingLocalStorage)),
	}
}

// FileSystemClose releases what fileSystem holds, the root directory of the
// OS backing.
func FileSystemClose(fileSystem sandbox.FileSystem) error {
	if osBacking, found := fileSystem.(*FileSystemOs); found {
		return osBacking.fileSystemOsRoot.Close()
	}
	return nil
}
