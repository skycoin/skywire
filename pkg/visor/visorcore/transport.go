// Package visorcore pkg/visor/visorcore/transport.go c3-vis-core
package visorcore

import (
	"context"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TransportManagerDeps is BuildTransportManager's input. ARClient and EB are `any` to keep
// net/http and appevent out of TinyGo.
type TransportManagerDeps struct {
	Log      *logging.Logger
	ARClient any
	EB       any
	Config   *transport.ManagerConfig
	Factory  network.ClientFactory

	// DmsgC, when non-nil, is registered as the dmsg transport client before Serve. The native
	// visor does that in init_dmsg and leaves it nil.
	DmsgC *dmsg.Client

	// Serve starts tm.Serve in a goroutine. The browser edge sets it, and native serves in its
	// own WaitGroup goroutine.
	Serve bool

	// DialOnlyClients are transport types registered after Serve, such as the browser edge's WS,
	// WT and WEBRTC. Native passes nil.
	DialOnlyClients []types.Type
}

// BuildTransportManager creates the manager and does the dmsg init, serve and dial-only
// registration in one order for both visors.
func BuildTransportManager(serveCtx context.Context, deps TransportManagerDeps) (*transport.Manager, error) {
	tm, err := transport.NewManager(deps.Log, deps.ARClient, deps.EB, deps.Config, deps.Factory)
	if err != nil {
		return nil, err
	}
	if deps.DmsgC != nil {
		tm.InitDmsgClient(serveCtx, deps.DmsgC)
	}
	if deps.Serve {
		go tm.Serve(serveCtx)
	}
	for _, t := range deps.DialOnlyClients {
		tm.InitClient(serveCtx, t, 0)
	}
	return tm, nil
}

// ICEURLs prefixes each STUN "host:port" with "stun:" for network.ClientFactory.ICEURLs.
func ICEURLs(stunServers []string) []string {
	if len(stunServers) == 0 {
		return nil
	}
	out := make([]string, 0, len(stunServers))
	for _, s := range stunServers {
		out = append(out, "stun:"+s)
	}
	return out
}
