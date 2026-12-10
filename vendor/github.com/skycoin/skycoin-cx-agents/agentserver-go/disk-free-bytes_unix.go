//go:build linux || darwin

package agentserver

import "syscall"

// diskFreeBytes is the space an unprivileged user may still write on the
// file system of folder, -1 when it cannot be read.
func diskFreeBytes(folder string) int64 {
	var fileSystem syscall.Statfs_t
	if err := syscall.Statfs(folder, &fileSystem); err != nil {
		return -1
	}
	return int64(fileSystem.Bavail) * int64(fileSystem.Bsize) //nolint:gosec,unconvert
}
