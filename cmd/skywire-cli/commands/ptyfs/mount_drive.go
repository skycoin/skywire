//go:build windows || darwin

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_drive.go c4-vis-cli
//
// mount on Windows and macOS, which mount a WebDAV address without a driver.
package cliptyfs

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// mountCommandsAdd registers mount, umount and webdav on RootCmd. The init in
// ptyfs.go calls it.
func mountCommandsAdd() {
	webdavFlagsAdd(mountCmd)
	RootCmd.AddCommand(mountCmd, umountCmd)
	webdavCommandAdd()
}

var mountCmd = &cobra.Command{
	Use:   "mount <pk>[@<host>:<port>] " + driveTargetUse,
	Short: "Mount a peer visor's filesystem as a network drive",
	Long: `mount shows the peer's files as a network drive until Ctrl-C. It serves
them as WebDAV at an address on this computer and lets the system mount that, so
no driver is needed. The files go over the peer's pty with its access rules.
A name works in place of <pk>: a contact (skywire cli contacts) or the hostname
of a visor attached to your hypervisor.

` + driveNotes + `
By default the local visor connects to the peer, over skynet first and then
dmsg. --transport picks one. <pk>@<host>:<port> goes over TCP to the peer's
'pty host' and --standalone uses its own dmsg client, both without the visor.`,
	Args:                  cobra.ExactArgs(2),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		at, err := driveTargetCheck(args[1])
		if err != nil {
			return fmt.Errorf("ptyfs: %w", err)
		}
		driveWindowCheck()
		return webdavTargetRun(cmd, args[0], func(ctx context.Context, url, peer string) error {
			defer driveLabelSet(url, driveLabel(args[0]))()
			if err := driveAttach(ctx, url, at, mountReadOnly); err != nil {
				return fmt.Errorf("ptyfs: mount %s: %w", at, err)
			}
			cmdutil.Eprintf("ptyfs: mounted %s -> %s, until Ctrl-C\n", at, peer) //nolint:errcheck
			<-ctx.Done()
			if err := driveDetach(at); err != nil {
				return fmt.Errorf("ptyfs: unmount %s: %w", at, err)
			}
			return nil
		})
	},
}

var umountCmd = &cobra.Command{
	Use:                   "umount " + driveTargetUse,
	Short:                 "Remove a network drive that mount left behind",
	Long:                  "umount removes a drive whose mount command is gone. Ctrl-C in a running mount removes its drive.",
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableFlagsInUseLine: true,
	RunE: func(_ *cobra.Command, args []string) error {
		at, err := driveTargetCheck(args[0])
		if err == nil {
			err = driveDetach(at)
		}
		if err != nil {
			return fmt.Errorf("ptyfs umount %s: %w", args[0], err)
		}
		return nil
	},
}

// driveLabel names the drive after the peer as the user typed it.
func driveLabel(target string) string {
	if _, peer, found := strings.Cut(target, "://"); found {
		target = peer
	}
	return "Skywire " + target
}

// driveCommand runs a mount tool of the system and returns what it printed as the error.
func driveCommand(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput() //nolint:gosec // a fixed system tool; the arguments are the drive's address and place
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.Join(strings.Fields(string(out)), " "))
	}
	return nil
}
