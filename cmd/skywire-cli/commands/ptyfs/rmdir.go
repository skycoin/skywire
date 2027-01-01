//go:build (linux && !android) || js

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/rmdir.go c4-vis-cli
package cliptyfs

import (
	"errors"
	"syscall"

	"github.com/0magnet/sftp"
)

// dirRemove removes the folder p. A peer reports one with files in it as a plain
// failure, and file managers empty a folder only after ENOTEMPTY.
func dirRemove(c *sftp.Client, p string) error {
	err := c.RemoveDirectory(p)
	var status *sftp.StatusError
	if !errors.As(err, &status) || status.FxCode() != sftp.ErrSSHFxFailure {
		return err
	}
	if entries, listErr := c.ReadDir(p); listErr == nil && len(entries) > 0 {
		return syscall.ENOTEMPTY
	}
	return err
}
