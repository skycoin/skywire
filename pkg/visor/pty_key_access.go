// Package visor pkg/visor/pty_key_access.go c3-vis-core
package visor

import (
	"fmt"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ptyKeyAccessOf converts the configured per-key limits for the pty host.
func ptyKeyAccessOf(entries []visorconfig.PtyKeyAccess) []pty.KeyAccess {
	out := make([]pty.KeyAccess, 0, len(entries))
	for _, entry := range entries {
		out = append(out, pty.KeyAccess{PK: entry.PK, Root: entry.Root})
	}
	return out
}

// ptyKeyAccessCheck refuses entries the pty host would have to refuse.
func ptyKeyAccessCheck(entries []visorconfig.PtyKeyAccess) error {
	for _, entry := range entries {
		if entry.Root != "" && !filepath.IsAbs(entry.Root) {
			return fmt.Errorf("pty.key_access root of %s must be an absolute path, got %q", entry.PK, entry.Root)
		}
	}
	return nil
}

// setPtyKeyAccessLive checks entries, saves them and gives them to the
// running pty host. A connection opened after the call gets the new limits.
func (v *Visor) setPtyKeyAccessLive(entries []visorconfig.PtyKeyAccess) error {
	if err := ptyKeyAccessCheck(entries); err != nil {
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
