// Package router pkg/router/rsn_oracle_routes.go c2-net-routing
//
// RSN-oracle 2-hop routes are computed from the source's and destination's own transports,
// without the TPD view.
package router

import (
	"context"
	"errors"
	"sort"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// errRSNOracleInert means no oracle is wired (SetDstTransportOracle), so fetchBestRoutes
// falls through.
var errRSNOracleInert = errors.New("rsn-oracle: no destination-transport oracle configured")

// oracleQueryTimeout bounds one destination query, short so an unanswerable peer falls
// through to the TPD route finder.
const oracleQueryTimeout = 14 * time.Second

// oracleLocalTp is the view of one of the source's own transports that the 2-hop
// computation needs.
type oracleLocalTp struct {
	id       uuid.UUID
	remotePK cipher.PubKey
	tpType   tptypes.Type
	// latencyMs is the measured RTT, as in the leg snapshot's latency_ms. 0 means never
	// sampled. It ranks first hops.
	latencyMs float64
	// remoteIP is the remote host ("" for dmsg or not serving), to skip a host a sibling tunnel
	// already uses.
	remoteIP string
}

// twoHopLeg is one disjoint S->I->D route: the intermediate plus the forward
// and reverse hop lists ready for DialOptions.ForwardHops / ReverseHops.
type twoHopLeg struct {
	Intermediate cipher.PubKey
	Forward      []routing.Hop // src -> I -> dst
	Reverse      []routing.Hop // dst -> I -> src
}

// computeDisjoint2HopRoutes returns src-I-dst legs with distinct intermediates, best first,
// max 0 uncapped. No DMSG.
func computeDisjoint2HopRoutes(
	src, dst cipher.PubKey,
	localTps []oracleLocalTp,
	dstEntries []*transport.Entry,
	opts *DialOptions,
	max int,
) ([]twoHopLeg, error) {
	if src == dst {
		return nil, errors.New("rsn-oracle 2-hop: src == dst")
	}

	srcByPeer := firstHopsByPeer(src, dst, localTps, opts)
	dstByPeer := lastHopsByPeer(src, dst, dstEntries)

	// Intersection: intermediates reachable from BOTH ends.
	intermediates := make([]cipher.PubKey, 0, len(srcByPeer))
	for peer := range srcByPeer {
		if _, ok := dstByPeer[peer]; ok {
			intermediates = append(intermediates, peer)
		}
	}
	if len(intermediates) == 0 {
		return nil, errors.New("rsn-oracle 2-hop: no shared intermediate between src and dst transports")
	}
	// Rank intermediates best first, since aux legs take them in order. The cost is the worse
	// hop's type preference.
	legCost := func(pk cipher.PubKey) int {
		s := tptypes.TypePreference(srcByPeer[pk].tpType)
		d := tptypes.TypePreference(dstByPeer[pk].tpType)
		if d > s {
			return d
		}
		return s
	}
	sort.SliceStable(intermediates, func(i, j int) bool {
		ci, cj := legCost(intermediates[i]), legCost(intermediates[j])
		if ci != cj {
			return ci < cj
		}
		return intermediates[i].String() < intermediates[j].String()
	})

	legs := make([]twoHopLeg, 0, len(intermediates))
	for _, i := range intermediates {
		s := srcByPeer[i]
		d := dstByPeer[i]
		fwd := []routing.Hop{
			// Carry the first hop's measured latency on the Hop, so later ranking sees it.
			{TpID: s.id, From: src, To: i, Latency: s.latencyMs},
			// Latency from the destination's own entry, 0 if omitted. rankFreeFirstHops fills it then.
			{TpID: d.id, From: i, To: dst, Latency: d.latencyMs},
		}
		legs = append(legs, twoHopLeg{
			Intermediate: i,
			Forward:      fwd,
			Reverse:      reverseHops(fwd),
		})
	}

	// First-hop latency outranks type preference, which ties on a uniform fleet. The sort is
	// stable.
	legs = rankLegsByPathLatency(legs, nil)
	if max > 0 && len(legs) > max {
		legs = legs[:max]
	}
	return legs, nil
}

// rankLegsByPathLatency orders legs by measured first-hop latency, unmeasured last. A nil
// latencyFor uses Hop.Latency.
func rankLegsByPathLatency(legs []twoHopLeg, latencyFor func(uuid.UUID) float64) []twoHopLeg {
	if len(legs) < 2 {
		return legs
	}
	fwds := make([][]routing.Hop, 0, len(legs))
	for _, l := range legs {
		if len(l.Forward) == 0 {
			continue
		}
		fwds = append(fwds, l.Forward)
	}
	return reorderLegsTo(legs, rankByPathLatency(fwds, latencyFor))
}

// reorderLegsTo orders legs like ranked, matched by first-hop transport ID. Unmatched legs
// go last, none dropped.
func reorderLegsTo(legs []twoHopLeg, ranked [][]routing.Hop) []twoHopLeg {
	if len(legs) < 2 || len(ranked) == 0 {
		return legs
	}
	byFirstHop := make(map[uuid.UUID]twoHopLeg, len(legs))
	for _, l := range legs {
		if len(l.Forward) == 0 {
			continue
		}
		byFirstHop[l.Forward[0].TpID] = l
	}
	out := make([]twoHopLeg, 0, len(legs))
	taken := make(map[uuid.UUID]struct{}, len(legs))
	for _, f := range ranked {
		if len(f) == 0 {
			continue
		}
		l, ok := byFirstHop[f[0].TpID]
		if !ok {
			continue
		}
		out = append(out, l)
		taken[f[0].TpID] = struct{}{}
	}
	for _, l := range legs {
		if len(l.Forward) == 0 {
			continue
		}
		if _, hit := taken[l.Forward[0].TpID]; hit {
			continue
		}
		out = append(out, l)
	}
	return out
}

// reconstructDstEntries rebuilds full transport entries from the destination's compact
// response.
func reconstructDstEntries(dst cipher.PubKey, resp *TransportQueryResponse) []*transport.Entry {
	if resp == nil {
		return nil
	}
	out := make([]*transport.Entry, 0, len(resp.Entries))
	for _, ce := range resp.Entries {
		out = append(out, transport.EntryFromCompact(dst, ce))
	}
	return out
}

// oracle2HopRoutes computes 2-hop legs for fetchBestRoutes and returns the first. With no
// oracle it returns errRSNOracleInert.
func (r *router) oracle2HopRoutes(ctx context.Context, log *logging.Logger, src, dst cipher.PubKey, opts *DialOptions) (fwd, rev []routing.Hop, err error) {
	if log == nil {
		log = r.logger
	}
	oracle := r.dstTransportOracle()
	if oracle == nil {
		return nil, nil, errRSNOracleInert
	}
	if r.tm == nil {
		return nil, nil, errors.New("rsn-oracle: transport manager not available")
	}

	// One query per (src, dst), shared through the plan cache for warm.plan_ttl. Per-dial
	// exclusions are applied afterwards.
	legs, err := r.oraclePlans.legsFor(ctx, src, dst, func(fctx context.Context) ([]twoHopLeg, error) {
		return r.fetchOraclePlan(fctx, oracle, src, dst, opts)
	})
	if err != nil {
		return nil, nil, err
	}
	if len(legs) == 0 {
		return nil, nil, errors.New("rsn-oracle 2-hop: no shared intermediate between src and dst transports")
	}
	// Seed the warm pool with every candidate, so the aux-leg path (addOneAuxLeg) finds a full
	// set.
	for _, l := range legs {
		r.warmRoutes.put(dst, 2, l.Forward, l.Reverse)
	}
	// For a diversify dial, re-rank through the shared entry point, which probes unmeasured
	// first hops and logs for `mux info`.
	if opts != nil && opts.DiversifyTransports {
		fwds := make([][]routing.Hop, 0, len(legs))
		for _, l := range legs {
			fwds = append(fwds, l.Forward)
		}
		legs = reorderLegsTo(legs, r.rankFreeFirstHops(ctx, opts, fwds, nil))
	}

	// Claim a distinct path per concurrent dial (held setup.plan_claim_ttl), since none sees
	// siblings yet. Advisory only.
	leg, claimed := r.oraclePlans.claim(src, dst, legs, func(l twoHopLeg) bool {
		return !(opts != nil && opts.DiversifyTransports && r.firstHopExcluded(l.Forward, opts))
	})
	if !claimed {
		if len(leg.Forward) == 0 {
			leg = legs[0]
		}
		if opts != nil {
			opts.note("oracle: every candidate claimed by a sibling dial; reusing the oldest claim, %s", leg.Intermediate.String())
		}
	} else if opts != nil {
		opts.note("oracle: claimed intermediate %s of %d candidates", leg.Intermediate.String(), len(legs))
	}
	log.WithField("candidates", len(legs)).
		WithField("claimed", claimed).
		Infof("RSN-oracle 2-hop route via intermediate %s (no TPD)", leg.Intermediate)
	return leg.Forward, leg.Reverse, nil
}

// TransportQueryDeliverer carries a signed transport query to the destination, dmsg-direct
// in phase 1.
type TransportQueryDeliverer interface {
	DeliverTransportQuery(ctx context.Context, dst cipher.PubKey, q *TransportQuery) (*TransportQueryResponse, error)
}

// fetchDstTransportsViaOracle has the RSN sign a query, delivers it to dst and returns
// dst's transports. No TPD.
func fetchDstTransportsViaOracle(
	ctx context.Context,
	rsnRPC *rpc.Client,
	deliverer TransportQueryDeliverer,
	src, dst cipher.PubKey,
) ([]*transport.Entry, error) {
	if rsnRPC == nil {
		return nil, errors.New("rsn-oracle: no RSN RPC client")
	}
	if deliverer == nil {
		return nil, errors.New("rsn-oracle: no query deliverer")
	}

	var signReply SignTransportQueryReply
	if err := rpcCall(ctx, rsnRPC, rpcName+".SignTransportQuery",
		&SignTransportQueryArgs{RequesterPK: src, TargetPK: dst}, &signReply); err != nil {
		return nil, err
	}
	q := signReply.Query
	if q == nil {
		return nil, errors.New("rsn-oracle: RSN returned nil query")
	}

	resp, err := deliverer.DeliverTransportQuery(ctx, dst, q)
	if err != nil {
		return nil, err
	}
	return reconstructDstEntries(dst, resp), nil
}

// fetchOraclePlan runs one oracle query and returns every disjoint 2-hop leg, best first.
func (r *router) fetchOraclePlan(fctx context.Context, oracle DstTransportOracle, src, dst cipher.PubKey, opts *DialOptions) ([]twoHopLeg, error) {
	// Bound the query short, so a destination that cannot answer falls through to the route
	// finder, not the dial deadline.
	qctx, cancel := context.WithTimeout(fctx, oracleQueryTimeout)
	defer cancel()
	dstEntries, qErr := oracle.DstTransports(qctx, src, dst)
	if qErr != nil {
		return nil, qErr
	}

	var localTps []oracleLocalTp
	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil || tp.Closed() {
			return true
		}
		if tp.Entry.Label == transport.LabelSetup {
			return true
		}
		localTps = append(localTps, oracleLocalTp{
			id:       tp.Entry.ID,
			remotePK: tp.Entry.RemoteEdge(src),
			tpType:   tp.Entry.Type,
			// Same field the leg snapshot reports as latency_ms, so the
			// ranking and the bench read one number.
			latencyMs: tp.GetLatency(),
			remoteIP:  tp.RemoteIP(),
		})
		return true
	})

	// Ask for every leg, so all free first hops are ranked. The pool sizes from this count,
	// before caller exclusions.
	if all, err := computeDisjoint2HopRoutes(src, dst, localTps, dstEntries, nil, 0); err == nil {
		r.oraclePlans.noteRouteBound(dst, distinctFirstHops(all))
	}
	return computeDisjoint2HopRoutes(src, dst, localTps, dstEntries, opts, 0)
}
