// Package cliskycoin cmd/skywire-cli/commands/skycoin/root.go c4-vis-cli
// skycoin-daemon and skycoin-web instances on a running visor. The
// underlying primitives — AddApp, SetAppEnv, SetAutoStart, StartApp,
// StopApp — are exposed as `skywire cli visor app *` subcommands;
// these wrappers chain the common workflows so operators don't have
// to script them by hand.
package cliskycoin

import (
	"github.com/spf13/cobra"
)

// RootCmd is wired into the main CLI tree from cmd/skywire-cli/commands/root.go.
var RootCmd = &cobra.Command{
	Use:   "skycoin",
	Short: "Manage skycoin-daemon / skycoin-web instances on the visor",
	Long: `Manage skycoin-daemon and skycoin-web instances on a running
visor — runtime equivalents of the SKYCOIND_* SKYENV knobs in
'skywire cli config gen'. Multi-instance daemons (one per
fibercoin) are added, configured, and started here without
editing skywire-config.json by hand.`,
}

func init() {
	RootCmd.AddCommand(daemonCmd)
	daemonCmd.AddCommand(
		daemonListCmd,
		daemonAddCmd,
		daemonStartCmd,
		daemonStopCmd,
	)
	daemonAddCmd.Flags().StringVar(&daemonAddFiberToml, "fiber-toml", "", "FIBER_TOML path (run a fibercoin chain instead of vanilla skycoin)")
	daemonAddCmd.Flags().IntVar(&daemonAddPort, "port", 0, "daemon HTTP port (0 = the first of 6420, 6422, ... that no other instance uses)")
	daemonAddCmd.Flags().StringVar(&daemonAddDataDir, "data-dir", "", "daemon data directory (empty = the coin's own default, which two instances of one coin cannot share)")
	daemonAddCmd.Flags().StringVar(&daemonAddAPISets, "api-sets", "", "comma-separated API sets to enable (empty = all)")
	daemonAddCmd.Flags().BoolVar(&daemonAddAutoStart, "autostart", false, "set auto_start on the new entry so it starts on visor boot")
	daemonAddCmd.Flags().BoolVar(&daemonAddStart, "start", false, "start the daemon immediately after configuring")
}

var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "skycoin-daemon instances (full nodes)",
}
