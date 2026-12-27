// Package clidmsg cmd/skywire-cli/commands/dmsg/sub.go c4-vis-cli
//
// Registers the standalone UDP to dmsg bridge as the `sub` subcommand of `skywire dmsg`.
package clidmsg

import (
	sub "github.com/skycoin/skywire/cmd/sub/commands"
)

func init() {
	// Mount the standalone RootCmd so cmd/sub and `skywire dmsg sub` share one definition.
	RootCmd.AddCommand(sub.RootCmd)
}
