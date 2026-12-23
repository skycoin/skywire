package cxtetrismatch

import (
	"io/fs"
	"os"
	"path/filepath"

	cxagents "github.com/skycoin/skycoin-cx-agents"
)

// matchSourceWrite writes the CX sources of the match below folder. TinyGo
// has no os.CopyFS.
func matchSourceWrite(folder string) error {
	return fs.WalkDir(cxagents.CxTetrisMatchFolders, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(folder, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := cxagents.CxTetrisMatchFolders.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
}
