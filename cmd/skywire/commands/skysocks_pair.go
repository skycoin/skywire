// Package commands cmd/skywire/commands/skysocks_pair.go c4-vis-cli
//
// `skywire app skysocks {serve,client}` wraps the existing commands, since one cobra
// Command cannot have two parents. App names are unchanged.
package commands

import (
	"github.com/spf13/cobra"

	ssc "github.com/skycoin/skywire/cmd/apps/skysocks-client/commands"
	ss "github.com/skycoin/skywire/cmd/apps/skysocks/commands"
)

// skysocksPairCmd is the visible `app skysocks`. The old `app skysocks-client` paths are
// hidden in root.go.
var skysocksPairCmd = &cobra.Command{
	Use:                   "skysocks",
	Short:                 "skywire socks5 proxy — pair of server (serve) and client (client) subcommands",
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	skysocksPairCmd.AddCommand(
		newDelegateAppCmd(
			"serve",
			"Run the skysocks server (was: `skywire app skysocks`)",
			ss.RootCmd,
		),
		newDelegateAppCmd(
			"client",
			"Run the skysocks client (was: `skywire app skysocks-client`)",
			ssc.RootCmd,
		),
	)
}
