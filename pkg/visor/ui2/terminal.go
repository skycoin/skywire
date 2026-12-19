// Package ui2 pkg/visor/ui2/terminal.go c3-vis-core
package ui2

import (
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// PtyWhitelist is the pty whitelist section of the terminal tab.
type PtyWhitelist struct {
	PK      string
	Entries []visorapi.PtyWhitelistEntry
	// Empty is true when pty.whitelist itself holds no key.
	Empty bool
	Err   string
}

func (wl PtyWhitelist) url(op string) string { return VisorURL(wl.PK, "pty-whitelist") + op }

// PtyFsMounts is the saved pty fs mounts section of the terminal tab.
type PtyFsMounts struct {
	PK     string
	Mounts []visorconfig.PtyFsMount
	Err    string
	// EditDir is the dir of the saved mount shown as an edit form.
	EditDir string
}

func (s PtyFsMounts) url(op string) string { return VisorURL(s.PK, "pty-fs-mounts") + op }

// ptyFsMountRemoteRoot is the remote root shown for m.
func ptyFsMountRemoteRoot(m visorconfig.PtyFsMount) string {
	if m.RemoteRoot == "" {
		return "/"
	}
	return m.RemoteRoot
}
