// Package visorapi pkg/visor/visorapi/pty_whitelist.go c3-vis-core
package visorapi

import "github.com/skycoin/skywire/pkg/cipher"

// PtyWhitelistSource says why a key may use this visor's pty.
type PtyWhitelistSource string

// The sources of a pty whitelist entry. Only PtyWhitelistSourceConfig can be
// removed with PtyWhitelistEdit.
const (
	PtyWhitelistSourceConfig     PtyWhitelistSource = "whitelist"
	PtyWhitelistSourceHypervisor PtyWhitelistSource = "hypervisor"
	PtyWhitelistSourceVisor      PtyWhitelistSource = "visor"
	// PtyWhitelistSourceTransitive is a key a connected hypervisor
	// vouched for, one of its own configured hypervisors.
	PtyWhitelistSourceTransitive PtyWhitelistSource = "transitive"
)

// PtyWhitelistEntry is one key allowed to use this visor's pty.
type PtyWhitelistEntry struct {
	PK cipher.PubKey `json:"pk"`
	// Sources lists every reason the key is allowed.
	Sources []PtyWhitelistSource `json:"sources"`
	// Implicit is true when the hypervisor config or the visor's own key
	// allows it, so rm and clear cannot take it away.
	Implicit bool `json:"implicit"`
}

// PtyWhitelist is the set of keys allowed to use this visor's pty, sftp and
// RPC. Whitelist is pty.whitelist as configured.
type PtyWhitelist struct {
	Entries   []PtyWhitelistEntry `json:"entries"`
	Whitelist []cipher.PubKey     `json:"whitelist"`
}

// PtyWhitelistEditIn is the argument of PtyWhitelistEdit.
type PtyWhitelistEditIn struct {
	// Op is "add", "rm" or "clear".
	Op  string
	PKs []cipher.PubKey
}
