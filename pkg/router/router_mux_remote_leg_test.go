// Package router pkg/router/router_mux_remote_leg_test.go c2-net-routing
//
// Tests the gate against legs whose reverse reuses a transport the destination already has,
// which it refuses after a full setup-node round trip.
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

// countingLegDialer counts Dial calls, since a doomed leg must never reach the setup node.
type countingLegDialer struct {
	rules routing.EdgeRules
	calls int
}

func (d *countingLegDialer) Dial(_ context.Context, _ *logging.Logger, _ *dmsg.Client, _ []cipher.PubKey, _ routing.BidirectionalRoute) (routing.EdgeRules, cipher.PubKey, error) {
	d.calls++
	return d.rules, cipher.PubKey{}, nil
}

// TestRemoteLegTransportIDsMirrorsDestinationLegs checks it reports live legs' far-end
// transports and drops pruned ones so they can be replaced.
func TestRemoteLegTransportIDsMirrorsDestinationLegs(t *testing.T) {
	r := newLegTestRouter(t)
	rg, desc := r.setupInitializingPrimary(t)

	local := desc.DstPK()
	peer := desc.SrcPK()

	// Primary leg: 1-hop direct, so the destination installs its ForwardRule
	// over the very same direct transport (fwd[0].TpID == rev[0].TpID).
	rg.mu.Lock()
	primaryTpID := rg.legs[0].tp.Entry.ID
	rg.mu.Unlock()
	rg.recordLegRoute(
		[]routing.Hop{{TpID: primaryTpID, From: local, To: peer}},
		[]routing.Hop{{TpID: primaryTpID, From: peer, To: local}},
	)

	require.Equal(t, []uuid.UUID{primaryTpID}, rg.remoteLegTransportIDs(),
		"the destination holds this leg on the direct transport; that is what a second leg must avoid")

	// An unrecorded leg contributes nothing rather than a zero UUID — the gate
	// degrades to today's behavior for legs it has no plan for.
	aux := r.makeAuxRules(t, desc, 1)
	auxTpID := aux.Forward.NextTransportID()
	nrg := &NoiseRouteGroup{rg: rg}
	require.NoError(t, r.appendRouteToGroup(nrg, aux))
	require.Equal(t, []uuid.UUID{primaryTpID}, rg.remoteLegTransportIDs(),
		"a leg with no recorded reverse must not synthesize an exclusion")

	// Record the aux leg's far end, then drop the PRIMARY: the surviving leg's
	// entry must remain and the dropped one's must disappear.
	auxRemote := uuid.New()
	rg.recordLegRoute(
		[]routing.Hop{{TpID: auxTpID, From: local, To: peer}},
		[]routing.Hop{{TpID: auxRemote, From: peer, To: local}},
	)
	require.ElementsMatch(t, []uuid.UUID{primaryTpID, auxRemote}, rg.remoteLegTransportIDs())

	require.NoError(t, r.RemoveMuxRouteByTransport(descOf(t, r, rg, desc), primaryTpID))
	require.Equal(t, []uuid.UUID{auxRemote}, rg.remoteLegTransportIDs(),
		"a pruned leg must free its far-end transport immediately, or the group can never re-grow over that link")
}

// descOf registers rg under desc in rgsNs (RemoveMuxRouteByTransport looks the
// group up there) and returns desc.
func descOf(t *testing.T, r *router, rg *RouteGroup, desc routing.RouteDescriptor) routing.RouteDescriptor {
	t.Helper()
	r.mx.Lock()
	delete(r.rgsRaw, desc)
	r.rgsNs[desc] = &NoiseRouteGroup{rg: rg}
	r.mx.Unlock()
	return desc
}

// TestAddMuxRouteByHopsRejectsCollidingReverseBeforeDial checks a leg whose reverse uses the
// destination's primary transport is dropped before any dial.
func TestAddMuxRouteByHopsRejectsCollidingReverseBeforeDial(t *testing.T) {
	r := newLegTestRouter(t)
	rg, desc := r.setupInitializingPrimary(t)
	nrg := &NoiseRouteGroup{rg: rg}
	r.mx.Lock()
	delete(r.rgsRaw, desc)
	r.rgsNs[desc] = nrg
	r.mx.Unlock()

	local := desc.DstPK()
	peer := desc.SrcPK()

	rg.mu.Lock()
	primaryTpID := rg.legs[0].tp.Entry.ID
	rg.mu.Unlock()
	// Primary: 1-hop direct in both directions — the shape that dominates the
	// live route_length_hist and the one that makes this collision the default.
	rg.recordLegRoute(
		[]routing.Hop{{TpID: primaryTpID, From: local, To: peer}},
		[]routing.Hop{{TpID: primaryTpID, From: peer, To: local}},
	)

	auxRules := r.makeAuxRules(t, desc, 1)
	auxTpID := auxRules.Forward.NextTransportID()
	dialer := &countingLegDialer{rules: auxRules}
	r.conf.RouteGroupDialer = dialer

	mid, _ := cipher.GenerateKeyPair()
	// Forward: 2-hop, disjoint first hop — passes the existing local guard.
	fwd := []routing.Hop{
		{TpID: auxTpID, From: local, To: mid},
		{TpID: uuid.New(), From: mid, To: peer},
	}
	// The cheapest 1-hop reverse, on the destination's primary-leg transport.
	badRev := []routing.Hop{{TpID: primaryTpID, From: peer, To: local}}

	err := r.AddMuxRouteByHops(desc, fwd, badRev)
	require.Error(t, err, "a leg the destination is certain to refuse must not be committed")
	require.Contains(t, err.Error(), "already carries one of its legs")
	require.Zero(t, dialer.calls, "the doomed leg must be dropped BEFORE the setup-node dial — that dial is the churn")
	require.Equal(t, 1, legCount(rg), "the working primary leg is untouched by the rejection")

	// The SAME forward over a reverse that leaves the destination on a free
	// transport is still accepted: the gate rejects the collision, not the leg.
	goodRev := []routing.Hop{
		{TpID: uuid.New(), From: peer, To: mid},
		{TpID: auxTpID, From: mid, To: local},
	}
	require.NoError(t, r.AddMuxRouteByHops(desc, fwd, goodRev))
	require.Equal(t, 1, dialer.calls)
	require.Equal(t, 2, legCount(rg))
	require.ElementsMatch(t, []uuid.UUID{primaryTpID, goodRev[0].TpID}, rg.remoteLegTransportIDs(),
		"the committed leg claims its far-end transport so the NEXT leg diverges from it too")
}

// TestWarmRoutePoolSkipsPlanCollidingWithRemoteLeg checks the plan cache, deduped on forward
// first hop only, does not keep serving a colliding reverse.
func TestWarmRoutePoolSkipsPlanCollidingWithRemoteLeg(t *testing.T) {
	p := newWarmRoutePool(defaultWarmPlanTTL)
	dst, _ := cipher.GenerateKeyPair()
	src, _ := cipher.GenerateKeyPair()
	mid, _ := cipher.GenerateKeyPair()

	fwdTp, revTp := uuid.New(), uuid.New()
	p.put(dst, 2,
		[]routing.Hop{{TpID: fwdTp, From: src, To: mid}, {TpID: uuid.New(), From: mid, To: dst}},
		[]routing.Hop{{TpID: revTp, From: dst, To: mid}, {TpID: uuid.New(), From: mid, To: src}},
	)

	// No far-end exclusions: the plan is served, as before.
	_, _, ok := p.bestPlan(dst, 2, nil, nil, nil)
	require.True(t, ok)

	// The caller's group already has a leg the destination holds on revTp.
	_, _, ok = p.bestPlan(dst, 2, nil, []uuid.UUID{revTp}, nil)
	require.False(t, ok, "a cached plan the destination would refuse must be a MISS, so the caller re-plans instead of re-dialing it")

	// A different far-end transport is not a collision.
	_, _, ok = p.bestPlan(dst, 2, nil, []uuid.UUID{uuid.New()}, nil)
	require.True(t, ok)
}
