// Package clivisor cmd/skywire-cli/commands/visor/ip.go c4-vis-cli
package clivisor

import (
	"fmt"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network"
)

func init() {
	RootCmd.AddCommand(ipCmd)
}

var ipCmd = &cobra.Command{
	Use:   "ip",
	Short: "IP information of network",
	Long:  "\n  IP information of network",
	Run: func(cmd *cobra.Command, _ []string) {
		mLog := logging.NewMasterLogger()
		mLog.SetLevel(logging.PanicLevel)
		logger := mLog.PackageLogger("visor_ip_information")

		// Ask the running visor for its STUN-resolved IP and NAT type, so results agree. Only
		// without a visor, run STUN with the embedded servers.
		if rpcClient, err := clirpc.Client(cmd.Flags()); err == nil {
			if ov, err := rpcClient.Overview(); err == nil {
				internal.PrintOutput(cmd.Flags(), ov.PublicIP,
					fmt.Sprintf("IP: %s\nPublic Status: %s\n", ov.PublicIP, ov.NATType))
				return
			}
		}

		// With no visor, run STUN ourselves. Its mapped address is the public IP, so no HTTP
		// lookup is needed.
		sc := network.GetStunDetails(deployment.Prod.StunServers, logger)
		var ip string
		if sc.PublicIP != nil {
			ip = sc.PublicIP.IP()
		}
		internal.PrintOutput(cmd.Flags(), ip,
			fmt.Sprintf("IP: %s\nPublic Status: %s\n", ip, sc.NATType.String()))
	},
}
