//go:build mobile

// Package visor pkg/visor/hypervisor_dmsg_ingest_mobile.go c3-vis-core
package visor

import (
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// hypervisorIngestClient on mobile returns nil unless hypervisor.dmsg_ingest is set, so
// there is no dmsg listener or battery cost. The local HTTP API still works.
func (v *Visor) hypervisorIngestClient(conf *visorconfig.HypervisorConfig) *dmsg.Client {
	if conf.DmsgIngest {
		return v.dmsgC
	}
	return nil
}
