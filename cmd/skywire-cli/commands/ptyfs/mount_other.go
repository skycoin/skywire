//go:build !linux && !windows && !darwin && !(js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_other.go c4-vis-cli
//
// Platforms without a mount of their own. The WebDAV drive works on all of them.
package cliptyfs

import (
	"errors"

	"github.com/spf13/cobra"
)

// mountCommandsAdd registers mount and webdav on RootCmd. The init in
// ptyfs.go calls it.
func mountCommandsAdd() {
	RootCmd.AddCommand(mountCmd)
	webdavCommandAdd()
}

var mountCmd = &cobra.Command{
	Use:           "mount <pk> <mountpoint>",
	Short:         "Mount a peer visor's filesystem (Linux, Windows and macOS only)",
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(_ *cobra.Command, _ []string) error {
		return errors.New("ptyfs: this system has no mount; serve the files with 'pty fs webdav' and open its address")
	},
}
