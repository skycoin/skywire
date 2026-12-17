//go:build linux || (js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_persist.go c4-vis-cli
package cliptyfs

import (
	"fmt"
	"os"
	"os/user"
	"strings"

	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// mountPersist is --persist on mount: save the entry instead of mounting here.
var mountPersist bool

const mountPersistUsage = "save the mount in the visor config; the visor mounts it now and at every start"

// mountsSave adds m to the visor's pty_fs_mounts, replacing one at the same dir.
func mountsSave(cmd *cobra.Command, m visorconfig.PtyFsMount) error {
	m = mountsLocalUserFill(m, mountUserCurrent())
	c, err := clirpc.Client(cmd.Flags())
	if err != nil {
		return err
	}
	mounts, err := visorapi.PtyFsMountsRead(c)
	if err != nil {
		return fmt.Errorf("ptyfs: %w", err)
	}
	if err := visorapi.PtyFsMountsWrite(c, visorapi.PtyFsMountsUpsert(mounts, m)); err != nil {
		if m.Transport != "" && strings.Contains(err.Error(), `unknown field "transport"`) {
			return fmt.Errorf("ptyfs: this visor predates saved mount transports; update it or save with --transport auto: %w", err)
		}
		return fmt.Errorf("ptyfs: %w", err)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "ptyfs: saved %s -> %s (remote-root=%s, transport=%s); the visor mounts it now and at every start\n", m.Dir, m.PK, mountRemoteRootOf(m), mountTransportOf(m))
	return err
}

// mountUserCurrent is the user who ran the command, or the user behind sudo.
// A root run has none, since root owning the mount is already the default.
func mountUserCurrent() string {
	if u, err := user.Current(); err == nil && u.Uid != "0" {
		return u.Username
	}
	if name := os.Getenv("SUDO_USER"); name != "root" {
		return name
	}
	return ""
}

// mountsLocalUserFill sets local_user to current when the entry has none, so
// every transport form saves the same owner for the visor's mount.
func mountsLocalUserFill(m visorconfig.PtyFsMount, current string) visorconfig.PtyFsMount {
	if m.LocalUser == "" {
		m.LocalUser = current
	}
	return m
}
