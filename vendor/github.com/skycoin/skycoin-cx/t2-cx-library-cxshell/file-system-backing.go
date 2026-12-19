//go:build !(tinygo && js)

package cxshell

import (
	"io/fs"

	"github.com/0magnet/websh/shell/backingfs"

	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-runtime-sandbox"
)

// fileSystemBacking is the websh file backing over the sandbox backing of
// the run. Every name passes sandbox.PathClean before it reaches the backing,
// so no name leaves its root, and the OS backing resolves it in an os.Root,
// which keeps symlinks inside too.
type fileSystemBacking struct {
	fileSystem sandbox.FileSystem
}

// fileSystemBackingPath validates relativePath, a path backingfs made relative.
func fileSystemBackingPath(relativePath string) (sandbox.FileSystemPathText, error) {
	if relativePath == "." {
		return sandbox.FileSystemPathText(relativePath), nil
	}
	cleaned, fileError := sandbox.PathClean(nil, []byte(relativePath))
	if fileError != nil {
		return "", &fs.PathError{Op: "open", Path: "/" + relativePath, Err: fs.ErrPermission}
	}
	return sandbox.FileSystemPathText(cleaned.Text()), nil
}

// FileOpen opens relativePath in the sandbox backing.
func (backing fileSystemBacking) FileOpen(relativePath string, flag int) (backingfs.BackingFile, error) {
	cleaned, err := fileSystemBackingPath(relativePath)
	if err != nil {
		return nil, err
	}
	return backing.fileSystem.FileSystemFileOpen(cleaned, flag)
}

// FileRemove removes the file or empty directory relativePath.
func (backing fileSystemBacking) FileRemove(relativePath string) error {
	cleaned, err := fileSystemBackingPath(relativePath)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemFileRemove(cleaned)
}

// DirectoryTreeCreate creates the directory relativePath and its parents.
func (backing fileSystemBacking) DirectoryTreeCreate(relativePath string) error {
	cleaned, err := fileSystemBackingPath(relativePath)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemDirectoryTreeCreate(cleaned)
}

// DirectoryTreeRemove removes relativePath and everything below it.
func (backing fileSystemBacking) DirectoryTreeRemove(relativePath string) error {
	cleaned, err := fileSystemBackingPath(relativePath)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemDirectoryTreeRemove(cleaned)
}

// DirectoryEntriesRead lists the directory relativePath.
func (backing fileSystemBacking) DirectoryEntriesRead(relativePath string) ([]backingfs.Entry, error) {
	cleaned, err := fileSystemBackingPath(relativePath)
	if err != nil {
		return nil, err
	}
	entries, err := backing.fileSystem.FileSystemDirectoryEntriesRead(cleaned)
	if err != nil {
		return nil, err
	}
	backingEntries := make([]backingfs.Entry, len(entries))
	for i, entry := range entries {
		backingEntries[i] = backingfs.Entry{Name: string(entry.FileSystemEntryName), Directory: entry.FileSystemEntryDirectory}
	}
	return backingEntries, nil
}
