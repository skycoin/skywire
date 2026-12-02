//go:build !(tinygo && js)

package cxshell

import (
	"io/fs"

	"github.com/0magnet/websh/shell/backingfs"

	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"
)

// fileSystemBacking is the websh file backing over the sandbox backing of
// the run. Every name passes sandbox.PathClean before it reaches the backing,
// so no name leaves its root, and the OS backing resolves it in an os.Root,
// which keeps symlinks inside too.
type fileSystemBacking struct {
	fileSystem sandbox.FileSystem
}

// fileSystemBackingPath validates name, a path backingfs made relative.
func fileSystemBackingPath(name string) (string, error) {
	if name == "." {
		return name, nil
	}
	cleaned, fileError := sandbox.PathClean(nil, []byte(name))
	if fileError != nil {
		return "", &fs.PathError{Op: "open", Path: "/" + name, Err: fs.ErrPermission}
	}
	return string(cleaned.Text()), nil
}

// FileOpen opens name in the sandbox backing.
func (backing fileSystemBacking) FileOpen(name string, flag int) (backingfs.BackingFile, error) {
	cleaned, err := fileSystemBackingPath(name)
	if err != nil {
		return nil, err
	}
	return backing.fileSystem.FileSystemFileOpen(cleaned, flag)
}

// FileRemove removes the file or empty directory name.
func (backing fileSystemBacking) FileRemove(name string) error {
	cleaned, err := fileSystemBackingPath(name)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemFileRemove(cleaned)
}

// DirectoryTreeCreate creates the directory name and its parents.
func (backing fileSystemBacking) DirectoryTreeCreate(name string) error {
	cleaned, err := fileSystemBackingPath(name)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemDirectoryTreeCreate(cleaned)
}

// DirectoryTreeRemove removes name and everything below it.
func (backing fileSystemBacking) DirectoryTreeRemove(name string) error {
	cleaned, err := fileSystemBackingPath(name)
	if err != nil {
		return err
	}
	return backing.fileSystem.FileSystemDirectoryTreeRemove(cleaned)
}

// DirectoryEntriesRead lists the directory name.
func (backing fileSystemBacking) DirectoryEntriesRead(name string) ([]backingfs.Entry, error) {
	cleaned, err := fileSystemBackingPath(name)
	if err != nil {
		return nil, err
	}
	entries, err := backing.fileSystem.FileSystemDirectoryEntriesRead(cleaned)
	if err != nil {
		return nil, err
	}
	result := make([]backingfs.Entry, len(entries))
	for i, entry := range entries {
		result[i] = backingfs.Entry{Name: entry.FileSystemEntryName, Directory: entry.FileSystemEntryDirectory}
	}
	return result, nil
}
