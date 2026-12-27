// Package commands cmd/skywire/commands/skynet_pair.go c4-vis-cli
//
// `skywire app skynet {srv,client}` wraps the skynet-srv and skynet-client commands.
// config.json app names "skynet" and "skynet-client" are unchanged.
package commands

import (
	"github.com/spf13/cobra"

	snc "github.com/skycoin/skywire/cmd/apps/skynet-client/commands"
	sn "github.com/skycoin/skywire/cmd/apps/skynet/commands"
)

var skynetPairCmd = &cobra.Command{
	Use:                   "skynet",
	Short:                 "skywire port forwarding — pair of server (srv) and client (client) subcommands",
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	skynetPairCmd.AddCommand(
		newDelegateAppCmd(
			"srv",
			"Run the skynet port-forwarding server (was: `skywire app skynet-srv`)",
			sn.RootCmd,
		),
		newDelegateAppCmd(
			"client",
			"Run the skynet port-forwarding client (was: `skywire app skynet-client`)",
			snc.RootCmd,
		),
	)
}
