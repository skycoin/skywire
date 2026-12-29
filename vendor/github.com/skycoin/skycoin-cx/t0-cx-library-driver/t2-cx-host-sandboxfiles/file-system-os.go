package sandboxfiles

import (
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// FileSystemOs is the OS backing, a directory of the host file system that
// every program path resolves in.
type FileSystemOs struct {
	fileSystemOsRoot *Root
}

// FileSystemOsOpen opens the host directory sandboxRoot as the OS backing.
func FileSystemOsOpen(sandboxRoot hostpath.SandboxRoot) (*FileSystemOs, *sandbox.FileError) {
	root, err := rootDirectoryOpen(sandboxRoot.Text())
	if err != nil {
		return nil, sandbox.FileErrorWrap(sandbox.FileOperationSandboxRootOpen, sandboxRoot.Text(), err)
	}
	return &FileSystemOs{fileSystemOsRoot: root}, nil
}

// FileSystemName is the host directory, which only the file log prints.
func (fileSystem *FileSystemOs) FileSystemName() sandbox.FileSystemLogName {
	return sandbox.FileSystemLogName(fileSystem.fileSystemOsRoot.Name())
}

// FileSystemFileOpen opens programPath in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileOpen(programPath sandbox.FileSystemPathText, flag int) (filetable.File, error) {
	file, err := rootFileOpen(fileSystem.fileSystemOsRoot, programPath, flag, 0o666)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// FileSystemFileRemove removes programPath in the root directory.
func (fileSystem *FileSystemOs) FileSystemFileRemove(programPath sandbox.FileSystemPathText) error {
	return fileSystem.fileSystemOsRoot.Remove(string(programPath))
}

// FileSystemDirectoryTreeCreate creates the directory programPath in the root.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeCreate(programPath sandbox.FileSystemPathText) error {
	return rootDirectoryTreeCreate(fileSystem.fileSystemOsRoot, programPath)
}

// FileSystemDirectoryTreeRemove removes programPath in the root and everything
// below.
func (fileSystem *FileSystemOs) FileSystemDirectoryTreeRemove(programPath sandbox.FileSystemPathText) error {
	return rootDirectoryTreeRemove(fileSystem.fileSystemOsRoot, programPath)
}

// FileSystemDirectoryEntriesRead returns the entries of the directory
// programPath.
func (fileSystem *FileSystemOs) FileSystemDirectoryEntriesRead(programPath sandbox.FileSystemPathText) ([]sandbox.FileSystemEntry, error) {
	entries, err := rootDirectoryEntriesRead(fileSystem.fileSystemOsRoot, programPath)
	if err != nil {
		return nil, err
	}
	fileSystemEntries := make([]sandbox.FileSystemEntry, len(entries))
	for i, entry := range entries {
		fileSystemEntries[i] = sandbox.FileSystemEntry{FileSystemEntryName: sandbox.FileSystemPathText(entry.Name()), FileSystemEntryDirectory: entry.IsDir()}
	}
	return fileSystemEntries, nil
}

// FileSystemWorkingDirectoryRead returns the working directory of cx.
// VIOLATION HOST-013: E, gives the program the path of the working directory of the host, needs the fixed path /.
func (fileSystem *FileSystemOs) FileSystemWorkingDirectoryRead() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}
