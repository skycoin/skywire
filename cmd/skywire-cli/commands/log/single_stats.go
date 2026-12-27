// Package clilog cmd/skywire-cli/commands/log/single_stats.go c4-vis-cli
//
// `cli log stats <pk> [path]` fetches /stats[/path]. Bare `stats` returns the index.
package clilog

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
)

func init() {
	RootCmd.AddCommand(singleStatsCmd)
}

var singleStatsCmd = &cobra.Command{
	Use:   "stats <pk> [path]",
	Short: "Fetch /stats[/path] from a remote visor",
	Long: `Fetch /stats from one visor over dmsghttp. Optional sub-path is
appended verbatim — e.g. ` + "`cli log stats <pk> uptime/breakdown`" + `
fetches /stats/uptime/breakdown. Response (JSON or 503 when the
visor hasn't wired its stats reader) prints to stdout.

Allowed for the remote visor's own key, its hypervisors and the keys on
its pty whitelist.`,
	Args: cobra.RangeArgs(1, 2),
	Run: func(cmd *cobra.Command, args []string) {
		log := logging.MustGetLogger("log-cli")
		pk, err := parseTargetPK(args[0])
		if err != nil {
			log.Fatal(err)
		}
		path := "/stats"
		if len(args) == 2 {
			// args[1] is appended verbatim; operators can include
			// query strings (?since=...) or sub-paths (/uptime/...).
			if !strings.HasPrefix(args[1], "/") {
				path += "/"
			}
			path += args[1]
		}

		ctx, cancel := cmdutil.SignalContext(context.Background(), log)
		defer cancel()

		hc, cleanup, err := dmsgHTTPClient(ctx, 30*time.Second)
		if err != nil {
			log.Fatal(err)
		}
		defer cleanup()

		if err := fetchSurveyEndpoint(ctx, hc, pk, path, cmdutil.Stdout()); err != nil {
			log.Fatal(err)
		}
	},
}
