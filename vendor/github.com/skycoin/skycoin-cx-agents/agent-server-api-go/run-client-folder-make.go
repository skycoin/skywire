package agentserverapi

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// RunClientParentFolderMake is the mkdir operation of a run client. It makes
// the missing folders above the file that pathFile names, relative to root.
// A path that leaves root, or passes a file or a symlink, makes nothing.
func RunClientParentFolderMake(root, pathFile string) error {
	content, err := os.ReadFile(pathFile)
	if err != nil {
		return err
	}
	return ParentFolderMake(root, string(content))
}

// ParentFolderMake makes the missing folders above file, a slash separated
// path relative to root, under the rules of RunClientParentFolderMake.
func ParentFolderMake(root, file string) error {
	if !fs.ValidPath(file) || file == "." || strings.ContainsAny(file, "\\\x00") {
		return fmt.Errorf("%q is not a clean path of a file below the root", file)
	}
	folder := path.Dir(file)
	if folder == "." {
		return nil
	}
	target := root
	for _, part := range strings.Split(folder, "/") {
		target = filepath.Join(target, part)
		found, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) {
			return os.MkdirAll(filepath.Join(root, filepath.FromSlash(folder)), 0o755)
		}
		if err != nil {
			return err
		}
		if !found.IsDir() {
			return fmt.Errorf("%s of %q is not a folder", part, file)
		}
	}
	return nil
}
