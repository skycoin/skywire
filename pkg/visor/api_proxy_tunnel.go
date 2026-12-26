// Package visor pkg/visor/api_proxy_tunnel.go c3-vis-core
// Closes one app tunnel so its standby pool replaces it, which `proxy mux rm` cannot do. The
// app owns the tunnel, so this is an op on its settings channel.
package visor

import (
	"fmt"

	"github.com/skycoin/skywire/pkg/app/appserver"
)

// CutAppTunnel queues closing the tunnel with route group port rgPort (desc.dst_port) and
// returns the op sequence. The app applies it on its next pull.
func (v *Visor) CutAppTunnel(appName string, rgPort uint16) (uint64, error) {
	if v.procM == nil {
		return 0, ErrProcManagerNotAvailable
	}
	if rgPort == 0 {
		return 0, fmt.Errorf("a tunnel is named by its route group port; pass --rg <port> (the dst_port 'proxy mux info' prints)")
	}
	// Resolve it against the live route groups so an unknown port is refused
	// here, with the candidate list, rather than being queued into silence.
	if _, err := v.findRouteDescForApp(appName, rgPort); err != nil {
		return 0, err
	}
	seq := v.procM.QueueAppOp(appName, appserver.AppOpCutTunnel, int64(rgPort))
	v.log.Infof("CutAppTunnel: queued cut of %s tunnel on port %d (op %d)", appName, rgPort, seq)
	return seq, nil
}
