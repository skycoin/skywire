//go:build !tinygo

package sandbox

import "os"

// Root is the directory every program path resolves in. With
// Go it is an os.Root, which keeps every path and symlink inside it.
type Root = os.Root

func rootDirectoryOpen(dir string) (*Root, error) {
	return os.OpenRoot(dir)
}

// rootFileOpen opens name in root with flag and perm, as os.OpenFile does.
// VIOLATION STRHOT-354: B, hands a path or text to Go or the OS, #412.
func rootFileOpen(root *Root, name string, flag int, perm os.FileMode) (*os.File, error) {
	return root.OpenFile(name, flag, perm)
}

// rootDirectoryTreeCreate creates the directory name in root and every
// missing directory above it, as os.MkdirAll does.
// VIOLATION STRHOT-362: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryTreeCreate(root *Root, name string) error {
	return root.MkdirAll(name, 0o777)
}

// rootDirectoryTreeRemove removes name in root and everything below it, as
// os.RemoveAll does. A symlink is removed itself, never what it points to.
// VIOLATION STRHOT-363: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryTreeRemove(root *Root, name string) error {
	return root.RemoveAll(name)
}

// rootDirectoryEntriesRead returns the entries of the directory name in root.
// VIOLATION STRHOT-364: B, hands a path to os.Root as a view of pool bytes, #412.
func rootDirectoryEntriesRead(root *Root, name string) ([]os.DirEntry, error) {
	directory, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	entries, readError := directory.ReadDir(-1)
	if closeError := directory.Close(); readError == nil {
		readError = closeError
	}
	return entries, readError
}
