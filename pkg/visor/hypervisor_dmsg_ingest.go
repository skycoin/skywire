//go:build !mobile

// Package visor pkg/visor/hypervisor_dmsg_ingest.go c3-vis-core
package visor

import (
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// hypervisorIngestClient returns the dmsg client for remote-visor RPC ingest. Desktop
// always gives it, and mobile gates it on hypervisor.dmsg_ingest.
func (v *Visor) hypervisorIngestClient(_ *visorconfig.HypervisorConfig) *dmsg.Client {
	return v.dmsgC
}
