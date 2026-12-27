// Package clidmsg cmd/skywire-cli/commands/dmsg/smb.go c4-vis-cli
//
// Registers the standalone SMTP to dmsg bridge as `skywire dmsg smb`, for hosts with no
// visor. A visor has `skywire cli mail` instead.
package clidmsg

import (
	smb "github.com/skycoin/skywire/cmd/smb/commands"
)

func init() {
	// Mount the standalone RootCmd so cmd/smb and `skywire dmsg smb` cannot drift apart.
	RootCmd.AddCommand(smb.RootCmd)
}
