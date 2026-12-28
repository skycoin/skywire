//go:build !linux && !(js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_saved_other.go c4-vis-cli
package cliptyfs

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// MountRun is nil, as the visor keeps no mounts on this system (visor.Options.PtyFsMountRun).
var MountRun func(context.Context, visorconfig.PtyFsMount, func() (net.Conn, error)) error

// MountClear does nothing in this build (visor.Options.PtyFsMountClear).
func MountClear(string) error { return nil }
