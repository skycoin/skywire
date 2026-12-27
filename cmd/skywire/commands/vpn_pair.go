// Package commands cmd/skywire/commands/vpn_pair.go c4-vis-cli
//
// `skywire app vpn {serve,client}` wraps vpn-server and vpn-client, calling Run directly
// to avoid cobra dispatch recursion. App names are unchanged.
package commands

import (
	"github.com/spf13/cobra"

	vpnc "github.com/skycoin/skywire/cmd/apps/vpn-client/commands"
	vpns "github.com/skycoin/skywire/cmd/apps/vpn-server/commands"
)

var vpnPairCmd = &cobra.Command{
	Use:                   "vpn",
	Short:                 "skywire VPN — pair of server (serve) and client (client) subcommands",
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	vpnPairCmd.AddCommand(
		newDelegateAppCmd(
			"serve",
			"Run the VPN server (was: `skywire app vpn-server`)",
			vpns.RootCmd,
		),
		newDelegateAppCmd(
			"client",
			"Run the VPN client (was: `skywire app vpn-client`)",
			vpnc.RootCmd,
		),
	)
}
