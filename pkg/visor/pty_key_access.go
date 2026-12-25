// Package visor pkg/visor/pty_key_access.go c3-vis-core
package visor

import (
	"os"
	"runtime"

	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ptyKeyAccessOf converts the configured per-key limits for the pty host.
func ptyKeyAccessOf(entries []visorconfig.PtyKeyAccess) []pty.KeyAccess {
	out := make([]pty.KeyAccess, 0, len(entries))
	for _, entry := range entries {
		out = append(out, pty.KeyAccess{PK: entry.PK, Root: entry.Root, User: entry.User, Users: entry.Users})
	}
	return out
}

// ptySftpChildCommand is the command the pty host runs to serve files as a
// key's user: this binary's hidden `cli pty sftp-server`.
func ptySftpChildCommand() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return []string{exe, "cli", "pty", "sftp-server"}
}

// ptyRsyncChildCommand is the command that serves rsync, or nil where this
// binary cannot start itself, as in the Android apps.
func ptyRsyncChildCommand() []string {
	exe, err := os.Executable()
	if err != nil || runtime.GOOS == "android" {
		return nil
	}
	return []string{exe, "cli", "pty", "rsync-server"}
}

// setPtyKeyAccessLive checks entries, saves them and gives them to the
// running pty host. A connection opened after the call gets the new limits.
func (v *Visor) setPtyKeyAccessLive(entries []visorconfig.PtyKeyAccess) error {
	if err := pty.KeyAccessCheck(ptyKeyAccessOf(entries)); err != nil {
		return err
	}
	if err := v.conf.UpdatePtyKeyAccess(entries); err != nil {
		return err
	}
	if v.dmsgPty != nil {
		return v.dmsgPty.KeyAccessSet(ptyKeyAccessOf(entries))
	}
	return nil
}
