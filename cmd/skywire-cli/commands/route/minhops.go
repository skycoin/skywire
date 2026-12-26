// Package cliroute cmd/skywire-cli/commands/route/minhops.go c4-vis-cli
package cliroute

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/cliroute"
)

func init() {
	RootCmd.AddCommand(minHopsCmd)
}

var minHopsCmd = &cobra.Command{
	Use:   "minhops <n>",
	Short: "Set minimum hops for route calculation at runtime",
	Long: `Set the routing.min_hops value on the running visor.

This affects all later route calculations without a restart. 1 allows a
direct route, 2 puts one visor in between, 0 turns routing off.
The visor saves the change to its config, so it survives a restart.
When that config was made from skywire.conf, the visor saves it there
too, so a later 'skywire autoconfig' run keeps it.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		n, err := strconv.ParseUint(args[0], 10, 16)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid hops value: %s", args[0]))
		}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if err := rpcClient.SetMinHops(uint16(n)); err != nil { //nolint:gosec
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.Catch(cmd.Flags(), cliout.Print(cmd, cliroute.MinHops{MinHops: int(n)}))
	},
}
