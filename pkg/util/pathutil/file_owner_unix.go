//go:build unix

// Package pathutil pkg/util/pathutil/file_owner_unix.go c0-com-util
package pathutil

import (
	"os"
	"syscall"
)

// fileOwnerCopy gives the file at path the owner and group of old.
func fileOwnerCopy(path, _ string, old os.FileInfo) error {
	want, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	created, err := os.Stat(path)
	if err != nil {
		return err
	}
	if have, ok := created.Sys().(*syscall.Stat_t); ok && have.Uid == want.Uid && have.Gid == want.Gid {
		return nil
	}
	return os.Chown(path, int(want.Uid), int(want.Gid))
}
