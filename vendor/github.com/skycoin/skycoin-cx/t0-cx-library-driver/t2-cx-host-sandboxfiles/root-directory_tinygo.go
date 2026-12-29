//go:build tinygo

package sandboxfiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// Root is the directory every program path resolves in.
// TinyGo has no os.Root, so this one checks the path in Go before the call:
// a path must be local and no part of it may be a symlink. A symlink made
// between the check and the call is not caught, which os.Root catches.
type Root struct {
	rootDirectory string
}

// rootEscape is the error os.Root gives for a path that
// leaves the root, so sandbox.FileErrorWrap maps it the same way.
var rootEscape = errors.New(sandbox.FileSystemPathEscapeText)

func rootDirectoryOpen(dir string) (*Root, error) {
	stat, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		return nil, &fs.PathError{Op: "openat", Path: dir, Err: syscall.ENOTDIR}
	}
	return &Root{rootDirectory: dir}, nil
}

// Name returns the directory as it was opened, as os.Root.Name does.
func (root *Root) Name() string {
	return root.rootDirectory
}

// Close does nothing, the root holds no descriptor.
func (root *Root) Close() error {
	return nil
}

// pathResolve returns programPath joined to the root, refusing a path that is
// not local or that passes through a symlink. Remove passes lastSymlinkAllowed,
// as it removes a symlink itself and never what it points to.
func (root *Root) pathResolve(operation string, programPath sandbox.FileSystemPathText, lastSymlinkAllowed bool) (string, error) {
	if !filepath.IsLocal(string(programPath)) {
		return "", &fs.PathError{Op: operation, Path: string(programPath), Err: rootEscape}
	}
	resolved := root.rootDirectory
	parts := strings.Split(filepath.Clean(string(programPath)), string(filepath.Separator))
	for i, part := range parts {
		resolved = filepath.Join(resolved, part)
		stat, err := os.Lstat(resolved)
		if err != nil {
			break
		}
		if stat.Mode()&fs.ModeSymlink != 0 && !(lastSymlinkAllowed && i == len(parts)-1) {
			return "", &fs.PathError{Op: operation, Path: string(programPath), Err: rootEscape}
		}
	}
	return filepath.Join(root.rootDirectory, string(programPath)), nil
}

// Open opens programPath in the root for reading.
func (root *Root) Open(programPath string) (*os.File, error) {
	return rootFileOpen(root, sandbox.FileSystemPathText(programPath), os.O_RDONLY, 0)
}

// Create creates or truncates programPath in the root.
func (root *Root) Create(programPath string) (*os.File, error) {
	return rootFileOpen(root, sandbox.FileSystemPathText(programPath), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// rootFileOpen opens programPath in root with flag and perm, as os.OpenFile
// does.
func rootFileOpen(root *Root, programPath sandbox.FileSystemPathText, flag int, perm os.FileMode) (*os.File, error) {
	path, err := root.pathResolve("openat", programPath, false)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(path, flag, perm)
}

// Remove removes programPath in the root, a file or an empty directory.
func (root *Root) Remove(programPath string) error {
	path, err := root.pathResolve("removeat", sandbox.FileSystemPathText(programPath), true)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// rootDirectoryTreeCreate creates the directory programPath in root and every
// missing directory above it, as os.MkdirAll does.
func rootDirectoryTreeCreate(root *Root, programPath sandbox.FileSystemPathText) error {
	path, err := root.pathResolve("mkdirat", programPath, false)
	if err != nil {
		return err
	}
	return os.MkdirAll(path, 0o777)
}

// rootDirectoryTreeRemove removes programPath in root and everything below it, as
// os.RemoveAll does. A symlink is removed itself, never what it points to.
func rootDirectoryTreeRemove(root *Root, programPath sandbox.FileSystemPathText) error {
	path, err := root.pathResolve("removeat", programPath, true)
	if err != nil {
		return err
	}
	return os.RemoveAll(path)
}

// rootDirectoryEntriesRead returns the entries of the directory programPath
// in root.
func rootDirectoryEntriesRead(root *Root, programPath sandbox.FileSystemPathText) ([]os.DirEntry, error) {
	path, err := root.pathResolve("openat", programPath, false)
	if err != nil {
		return nil, err
	}
	return os.ReadDir(path)
}
