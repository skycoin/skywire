package ui2

import "github.com/skycoin/skywire/pkg/visor/visorapi"

// PtyWhitelist is the pty whitelist section of the terminal tab.
type PtyWhitelist struct {
	PK      string
	Entries []visorapi.PtyWhitelistEntry
	// Empty is true when pty.whitelist itself holds no key.
	Empty bool
	Err   string
}

func (wl PtyWhitelist) url(op string) string { return VisorURL(wl.PK, "pty-whitelist") + op }
