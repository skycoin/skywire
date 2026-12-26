// Package router pkg/router/router_mux_ops_test.go c2-net-routing
//
// Runtime-added mux legs must record their full forward route, or MuxStats shows the first
// intermediate as the exit.
package router

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// stubLegDialer returns prebuilt edge rules without a setup node, so the real add-leg
// sequence runs in-process.
type stubLegDialer struct{ rules routing.EdgeRules }

func (d stubLegDialer) Dial(_ context.Context, _ *logging.Logger, _ *dmsg.Client, _ []cipher.PubKey, _ routing.BidirectionalRoute) (routing.EdgeRules, cipher.PubKey, error) {
	return d.rules, cipher.PubKey{}, nil
}

// TestAddMuxRouteByHopsRecordsLegHopsInMuxStats checks a runtime-added leg shows its full
// hop chain, keyed by the first hop's TpID.
func TestAddMuxRouteByHopsRecordsLegHopsInMuxStats(t *testing.T) {
	r := newLegTestRouter(t)

	// A live, mux-enabled route group registered in rgsNs — the state every
	// runtime add-leg caller requires before it will append.
	rg, desc := r.setupInitializingPrimary(t)
	nrg := &NoiseRouteGroup{rg: rg}
	r.mx.Lock()
	delete(r.rgsRaw, desc)
	r.rgsNs[desc] = nrg
	r.mx.Unlock()

	// The aux rules and first-hop transport, as a successful setup-node dial returns them.
	auxRules := r.makeAuxRules(t, desc, 1)
	auxTpID := auxRules.Forward.NextTransportID()
	r.conf.RouteGroupDialer = stubLegDialer{rules: auxRules}

	// Planned route: this visor (DstPK) to mid to the far peer (SrcPK), as AddMuxRouteByHops
	// checks it.
	local := desc.DstPK()
	peer := desc.SrcPK()
	mid, _ := cipher.GenerateKeyPair()
	fwd := []routing.Hop{
		{TpID: auxTpID, From: local, To: mid},
		{TpID: uuid.New(), From: mid, To: peer},
	}
	rev := []routing.Hop{
		{TpID: uuid.New(), From: peer, To: mid},
		{TpID: auxTpID, From: mid, To: local},
	}

	require.NoError(t, r.AddMuxRouteByHops(desc, fwd, rev))

	// The added leg must report every hop to the destination.
	info := rg.MuxStats()
	require.True(t, info.MuxEnabled)
	require.Len(t, info.Legs, 2, "primary + the runtime-added aux leg")

	var aux *MuxLeg
	for i := range info.Legs {
		if info.Legs[i].TransportID == auxTpID.String() {
			aux = &info.Legs[i]
		}
	}
	require.NotNil(t, aux, "the added leg must appear in MuxStats on its first-hop transport")
	require.Len(t, aux.Hops, 2, "an aux-added leg reports its whole chain, not just the first-hop remote")
	require.Equal(t, auxTpID.String(), aux.Hops[0].TpID, "hop 0 rides the leg's own transport — the legHopsFor key")
	require.Equal(t, local.String(), aux.Hops[0].From, "the chain starts at this visor")
	require.Equal(t, mid.String(), aux.Hops[0].To, "the first hop lands on the intermediate")
	require.Equal(t, peer.String(), aux.Hops[1].To, "the last hop ends at the destination, not the intermediate")
}
