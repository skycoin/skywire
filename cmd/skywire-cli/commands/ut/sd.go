// Package cliut cmd/skywire-cli/commands/ut/sd.go c4-vis-cli
//
// `cli ut sd` shows uptime from service-discovery heartbeats that visors already send
// when registering, so it is the cheapest source.
package cliut

import (
	"fmt"

	"github.com/skycoin/skywire/cmd/skywire-cli/cliuptime"
)

func init() {
	dep := getDeployment()
	utCmd.AddCommand(cliuptime.NewCmd(cliuptime.Config{
		Use:        "sd",
		DefaultURL: dep.ServiceDiscovery,
		Short:      "query service-discovery integrated uptime tracker",
		Long: fmt.Sprintf(`Query the Service-Discovery integrated uptime endpoint.

%s/uptimes

Default is v2 (includes daily percentages). Pass -T / --timeline to
request v3 and render the per-5-minute bitmap as 24 hourly blocks.`, dep.ServiceDiscovery),
	}))
}
