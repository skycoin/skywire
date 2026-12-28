// Package ptyfsmount pkg/ptyfsmount/mount.go c2-vis-pty
//
// The setting of one mount, shared by the visor config and the programs that mount.
package ptyfsmount

import "github.com/skycoin/skywire/pkg/cipher"

// Mount is a peer visor's filesystem, served by its sftp-over-pty
// subsystem, that the visor mounts at Dir and keeps mounted.
type Mount struct {
	PK         cipher.PubKey `json:"pk"`
	Dir        string        `json:"dir"`
	RemoteRoot string        `json:"remote_root,omitempty"`
	ReadOnly   bool          `json:"read_only,omitempty"`
	// Transport is "dmsg", "skynet", or empty for auto (skynet, then dmsg).
	Transport string `json:"transport,omitempty"`
	// LocalUser owns the mounted files, which other local users may then
	// open as their mode allows. Empty keeps the mount to the visor's user.
	LocalUser string `json:"local_user,omitempty"`
	// RemoteUser asks the peer to serve the files as that account. The peer
	// allows it only if its pty.key_access lists that user for this visor.
	RemoteUser string `json:"remote_user,omitempty"`
}

// The values of Transport.
const (
	TransportAuto   = "auto"
	TransportDmsg   = "dmsg"
	TransportSkynet = "skynet"
)
