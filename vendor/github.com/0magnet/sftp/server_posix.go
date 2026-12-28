//go:build !windows
// +build !windows

package sftp

import (
	"io/fs"
	"os"
)

func (s *Server) openfile(path string, flag int, mode fs.FileMode) (file, error) {
	f, err := os.OpenFile(path, flag, mode)
	if err != nil {
		return nil, err
	}
	return posixFile{f}, nil
}

// posixFile lists a directory with Readdir of this package.
type posixFile struct {
	*os.File
}

func (f posixFile) Readdir(n int) ([]os.FileInfo, error) { return Readdir(f.File, n) }

func (s *Server) lstat(name string) (os.FileInfo, error) {
	return os.Lstat(name)
}

func (s *Server) stat(name string) (os.FileInfo, error) {
	return os.Stat(name)
}
