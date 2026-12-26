//go:build unix

// Package dmsgscp pkg/dmsg/dmsgscp/partial_file_unix.go c3-net-dmsg
package dmsgscp

import (
	"os"
	"syscall"
)

// ownerCopy gives f the owner of the file it replaces. A visor running as root
// would otherwise take over the files it writes.
func ownerCopy(f *os.File, replaced os.FileInfo) error {
	old, ok := replaced.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if fresh, ok := info.Sys().(*syscall.Stat_t); ok && fresh.Uid == old.Uid && fresh.Gid == old.Gid {
		return nil
	}
	if err := f.Chown(int(old.Uid), int(old.Gid)); err != nil {
		return err
	}
	return f.Chmod(replaced.Mode().Perm())
}
