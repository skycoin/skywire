//go:build darwin

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_drive_darwin.go c4-vis-cli
package cliptyfs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const driveTargetUse = "<dir>"

const driveNotes = `  mkdir -p ~/peer
  skywire cli pty fs mount <pk> ~/peer

Other users of this Mac can read the drive's address with the mount command and
use the files while it is mounted.
`

// driveTargetCheck returns the directory as an absolute path.
func driveTargetCheck(at string) (string, error) {
	at, err := filepath.Abs(at)
	if err != nil {
		return "", err
	}
	return at, nil
}

// driveWindowCheck has nothing to warn about on macOS.
func driveWindowCheck() {}

// driveLabelSet does nothing, as Finder shows the name driveAttach gives.
func driveLabelSet(_, _ string) (remove func()) { return func() {} }

func driveAttach(ctx context.Context, url, at string, readOnly bool) error {
	if fi, err := os.Stat(at); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("not a directory")
	}
	// -S fails instead of opening a window when the drive does not answer.
	args := []string{"-S", "-v", filepath.Base(at)}
	if readOnly {
		args = append(args, "-o", "rdonly")
	}
	return driveCommand(ctx, "/sbin/mount_webdav", append(args, url, at)...)
}

func driveDetach(at string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if driveCommand(ctx, "/sbin/umount", at) == nil {
		return nil
	}
	// Busy, as when Finder has it open.
	return driveCommand(ctx, "/sbin/umount", "-f", at)
}
