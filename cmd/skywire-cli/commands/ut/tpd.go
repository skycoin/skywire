// Package cliut cmd/skywire-cli/commands/ut/tpd.go c4-vis-cli
//
// `cli ut tpd` shows uptime from transport-discovery via the shared cliuptime factory,
// fetching v3 by default, the version mirrored over CXO.
package cliut

import (
	"fmt"

	"github.com/skycoin/skywire/cmd/skywire-cli/cliuptime"
)

func init() {
	dep := getDeployment()
	utCmd.AddCommand(cliuptime.NewCmd(cliuptime.Config{
		Use:        "tpd",
		DefaultURL: dep.TransportDiscovery,
		Short:      "query TPD integrated uptime tracker",
		Long: fmt.Sprintf(`Query the Transport-Discovery integrated uptime endpoint.

%s/uptimes

Same response shape as sd / mdisc / ut — v1 (pk+on), v2 (+ daily %%),
v3 (+ per-5-minute timeline bitmap). Default is v3 (the version the
deployment mirrors over CXO, so it hits the cache instead of live dmsg);
pass --v v1|v2 for the older shapes, or use the graph subcommand to
render the v3 bitmap as 24 hourly blocks.

Populated by visor heartbeats + transport registrations; the same
data feeds into the rewards pipeline.`, dep.TransportDiscovery),
	}))
}
