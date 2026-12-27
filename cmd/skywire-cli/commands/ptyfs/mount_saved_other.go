//go:build !linux && !(js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_saved_other.go c4-vis-cli
package cliptyfs

import (
	"context"
	"errors"
	"net"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// MountRun reports that the visor keeps no mounts on this system (visor.Options.PtyFsMountRun).
func MountRun(context.Context, visorconfig.PtyFsMount, func() (net.Conn, error)) error {
	return errors.New("ptyfs: the visor keeps mounts only on Linux; run 'pty fs mount' instead")
}

// MountClear does nothing in this build (visor.Options.PtyFsMountClear).
func MountClear(string) error { return nil }
