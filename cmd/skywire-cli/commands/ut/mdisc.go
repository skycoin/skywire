// Package cliut cmd/skywire-cli/commands/ut/mdisc.go c4-vis-cli
//
// `cli ut mdisc` shows uptime from dmsg-discovery, based on dmsg session activity, the
// best check that a visor is reachable over dmsg.
package cliut

import (
	"fmt"

	"github.com/skycoin/skywire/cmd/skywire-cli/cliuptime"
)

func init() {
	dep := getDeployment()
	utCmd.AddCommand(cliuptime.NewCmd(cliuptime.Config{
		Use:        "mdisc",
		DefaultURL: dep.DmsgDiscovery,
		Short:      "query DMSG-discovery integrated uptime tracker",
		Long: fmt.Sprintf(`Query the DMSG-Discovery integrated uptime endpoint.

%s/uptimes

Default is v2 (includes daily percentages). Pass -T / --timeline to
request v3 and render the per-5-minute bitmap as 24 hourly blocks.`, dep.DmsgDiscovery),
	}))
}
