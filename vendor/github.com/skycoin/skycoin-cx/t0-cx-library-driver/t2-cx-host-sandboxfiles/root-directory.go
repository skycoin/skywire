//go:build !tinygo

package sandboxfiles

import (
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// Root is the directory every program path resolves in. With
// Go it is an os.Root, which keeps every path and symlink inside it.
type Root = os.Root

func rootDirectoryOpen(dir string) (*Root, error) {
	return os.OpenRoot(dir)
}

// rootFileOpen opens programPath in root with flag and perm, as os.OpenFile does.
// VIOLATION STRHOT-354: B, hands a path or text to Go or the OS, #412.
func rootFileOpen(root *Root, programPath sandbox.FileSystemPathText, flag int, perm os.FileMode) (*os.File, error) {
	return root.OpenFile(string(programPath), flag, perm)
}

// rootDirectoryTreeCreate creates the directory programPath in root and every
// missing directory above it, as os.MkdirAll does.
// VIOLATION STRHOT-362: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryTreeCreate(root *Root, programPath sandbox.FileSystemPathText) error {
	return root.MkdirAll(string(programPath), 0o777)
}

// rootDirectoryTreeRemove removes programPath in root and everything below it, as
// os.RemoveAll does. A symlink is removed itself, never what it points to.
// VIOLATION STRHOT-363: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryTreeRemove(root *Root, programPath sandbox.FileSystemPathText) error {
	return root.RemoveAll(string(programPath))
}

// rootDirectoryEntriesRead returns the entries of the directory programPath
// in root.
// VIOLATION STRHOT-364: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryEntriesRead(root *Root, programPath sandbox.FileSystemPathText) ([]os.DirEntry, error) {
	directory, err := root.Open(string(programPath))
	if err != nil {
		return nil, err
	}
	entries, readError := directory.ReadDir(-1)
	if closeError := directory.Close(); readError == nil {
		readError = closeError
	}
	return entries, readError
}
