package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// carrierCandPath builds a two-hop candidate whose first hop has a derivable ID of type t,
// since ranking reads the carrier from the ID.
func carrierCandPath(t tptypes.Type) []routing.Hop {
	src, _ := cipher.GenerateKeyPair()
	mid, _ := cipher.GenerateKeyPair()
	dst, _ := cipher.GenerateKeyPair()
	return []routing.Hop{
		{TpID: transport.MakeTransportID(src, mid, t), From: src, To: mid},
		{TpID: uuid.New(), From: mid, To: dst, Latency: rankCandTailMs},
	}
}

// A hole-punched UDP first hop must not outrank a TCP one just for a faster ping.
func TestRankByPathLatency_CarrierClassBeatsLatency(t *testing.T) {
	sudph := carrierCandPath(tptypes.SUDPH)
	stcpr := carrierCandPath(tptypes.STCPR)
	lat := map[uuid.UUID]float64{
		sudph[0].TpID: 20, // the fast one...
		stcpr[0].TpID: 60, // ...and the one that actually carries traffic
	}
	latencyFor := func(id uuid.UUID) float64 { return lat[id] }

	ranked := rankByPathLatency([][]routing.Hop{sudph, stcpr}, latencyFor)
	require.Equal(t, stcpr[0].TpID, ranked[0][0].TpID,
		"a 60ms stcpr candidate must outrank a 20ms sudph one")
	require.Len(t, ranked, 2, "this is an ordering, not a filter: the sudph route is still dialable and still poolable")
}

// The order is direct TCP/QUIC, hole-punched UDP, webrtc, then dmsg and unknown. Latencies
// are reversed so only the class explains it.
func TestRankByPathLatency_CarrierClassOrder(t *testing.T) {
	dmsg := carrierCandPath(tptypes.DMSG)
	webrtc := carrierCandPath(tptypes.WEBRTC)
	sudph := carrierCandPath(tptypes.SUDPH)
	squicr := carrierCandPath(tptypes.QUIC)
	lat := map[uuid.UUID]float64{
		dmsg[0].TpID:   10,
		webrtc[0].TpID: 20,
		sudph[0].TpID:  30,
		squicr[0].TpID: 40,
	}
	latencyFor := func(id uuid.UUID) float64 { return lat[id] }

	ranked := rankByPathLatency([][]routing.Hop{dmsg, webrtc, sudph, squicr}, latencyFor)
	require.Equal(t, []uuid.UUID{squicr[0].TpID, sudph[0].TpID, webrtc[0].TpID, dmsg[0].TpID},
		firstTpIDs(ranked))
}

// Within a class latency decides and unmeasured is last. An unmeasured stcpr route still
// ranks above a measured sudph one.
func TestRankByPathLatency_LatencyAndUnmeasuredWithinAClass(t *testing.T) {
	fast := carrierCandPath(tptypes.STCPR)
	slow := carrierCandPath(tptypes.STCPR)
	unmeasured := carrierCandPath(tptypes.STCPR)
	sudph := carrierCandPath(tptypes.SUDPH)
	lat := map[uuid.UUID]float64{
		fast[0].TpID:  39,
		slow[0].TpID:  470,
		sudph[0].TpID: 5,
	}
	latencyFor := func(id uuid.UUID) float64 { return lat[id] }

	ranked := rankByPathLatency([][]routing.Hop{slow, unmeasured, sudph, fast}, latencyFor)
	require.Equal(t, []uuid.UUID{fast[0].TpID, slow[0].TpID, unmeasured[0].TpID, sudph[0].TpID},
		firstTpIDs(ranked))
}

// An underivable carrier classes with the others, so ranking falls back to latency order.
func TestFirstHopCarrierClass_UnknownAndEmpty(t *testing.T) {
	require.Equal(t, carrierClassOther, firstHopCarrierClass(nil))
	require.Equal(t, carrierClassOther, firstHopCarrierClass(rankCandPath(uuid.New(), 2)))
	require.Equal(t, carrierClassDirect, firstHopCarrierClass(carrierCandPath(tptypes.STCP)))
}

// swtr and swsr are resolved QUIC and TCP links, classed with stcpr and squicr.
func TestRankByPathLatency_BrowserCarriersAreDirect(t *testing.T) {
	for _, typ := range []tptypes.Type{tptypes.WT, tptypes.WS} {
		direct := carrierCandPath(typ)
		webrtc := carrierCandPath(tptypes.WEBRTC)
		lat := map[uuid.UUID]float64{webrtc[0].TpID: 10, direct[0].TpID: 80}
		ranked := rankByPathLatency([][]routing.Hop{webrtc, direct}, func(id uuid.UUID) float64 { return lat[id] })
		require.Equal(t, direct[0].TpID, ranked[0][0].TpID, "%s first hop must outrank webrtc", typ)
		require.Equal(t, carrierClassDirect, firstHopCarrierClass(direct), "%s", typ)
	}
}
