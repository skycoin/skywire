// Package clivisor cmd/skywire-cli/commands/visor/root.go c4-vis-cli
package clivisor

import (
	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/cmd/skywire-cli/commands/visor/ping"
	"github.com/skycoin/skywire/pkg/logging"
)

var logger = logging.MustGetLogger("skywire-cli")

func init() {
	RootCmd.PersistentFlags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	RootCmd.AddCommand(ping.RootCmd)
	pqCommandsAdd()
}

// RootCmd contains commands that interact with the skywire-visor
var RootCmd = &cobra.Command{
	Use:   "visor",
	Short: "Query the Skywire Visor",
}
