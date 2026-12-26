// Package router pkg/router/setup_batch.go c2-net-routing
//
// Setup-node side of batched route setup (routing/batch_route.go). It merges per-hop RPCs,
// and members fail alone.
package router

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// batchMember is one admitted route plus everything the batch computed for it.
type batchMember struct {
	id       uint32
	route    routing.BidirectionalRoute
	initEdge routing.EdgeRules
	respEdge routing.EdgeRules

	// interByAddr is this member's own intermediary rules by "pk:port", for teardown and failure
	// attribution.
	interByAddr map[string][]routing.Rule

	// installed tracks only THIS member's successfully installed rules, so a
	// member that fails late is torn down without disturbing its siblings.
	installed *installedRules

	err string
}

// fail records the member's first error. Later errors are ignored — the first
// one is the cause, the rest are consequences.
func (m *batchMember) fail(format string, a ...any) {
	if m.err == "" {
		m.err = fmt.Sprintf(format, a...)
	}
}

// result renders the member as a wire result.
func (m *batchMember) result() routing.BatchRouteResult {
	if m.err != "" {
		return routing.BatchRouteResult{ID: m.id, Error: m.err}
	}
	return routing.BatchRouteResult{ID: m.id, Rules: m.initEdge}
}

// BatchSavings compares merged RPCs (ID reservation and intermediary install) with separate
// requests.
type BatchSavings struct {
	Routes    int
	Issued    int
	Coalesced int
}

// Saved is the per-hop RPC count the coalescing removed.
func (s BatchSavings) Saved() int {
	if s.Coalesced <= s.Issued {
		return 0
	}
	return s.Coalesced - s.Issued
}

// CreateRouteGroupBatch installs all routes, one result per member in order, even if the
// whole batch fails.
func CreateRouteGroupBatch(
	ctx context.Context,
	dialer network.Dialer,
	pool *ClientPool,
	batch routing.BidirectionalRouteBatch,
	metrics setupmetrics.Metrics,
) (results []routing.BatchRouteResult, savings BatchSavings) {
	if len(batch.Routes) == 0 {
		return nil, BatchSavings{}
	}

	src, dst := batch.Src(), batch.Dst()
	log := logging.MustGetLogger(fmt.Sprintf("batch:%s->%s", src, dst))

	members := make([]*batchMember, 0, len(batch.Routes))
	for i := range batch.Routes {
		members = append(members, &batchMember{
			id:          batch.Routes[i].ID,
			route:       batch.Routes[i].Route,
			interByAddr: make(map[string][]routing.Rule),
			installed:   newInstalledRules(),
		})
	}
	savings.Routes = len(members)

	collector, haveCollector := metrics.(*setupmetrics.Collector)
	if haveCollector {
		collector.RecordSetupKind(setupmetrics.SetupKindBatch, len(members))
	}

	// Bad routes and open breakers drop alone. Recording closures must resolve once, or a
	// breaker stays blocked.
	admitted := make([]*batchMember, 0, len(members))
	finishers := make([]func(*error), len(members))
	for i, m := range members {
		if err := m.route.Check(); err != nil {
			m.fail("invalid route: %v", err)
			continue
		}
		if haveCollector {
			probes := &setupmetrics.ProbeHolder{}
			finishers[i] = collector.RecordRouteContextProbes(
				ctx, m.route.Desc.SrcPK(), m.route.Desc.DstPK(), len(m.route.Forward), probes)
			if ok, reason := collector.AllowDestination(m.route.Desc.DstPK(), probes); !ok {
				m.fail("%v: %s", ErrCircuitOpen, reason)
				continue
			}
			if blocked, reason := batchIntermediateBlocked(collector, probes, m.route); blocked {
				m.fail("%v: intermediate %s", ErrCircuitOpen, reason)
				continue
			}
		}
		admitted = append(admitted, m)
	}
	defer func() {
		for i, fin := range finishers {
			if fin == nil {
				continue
			}
			var err error
			if members[i].err != "" {
				err = errors.New(members[i].err)
			}
			fin(&err)
		}
	}()

	if len(admitted) == 0 {
		return batchResults(members), savings
	}

	// One reserver over every member's hops, so each PK is dialed and asked once.
	paths := make([][]routing.Hop, 0, 2*len(admitted))
	for _, m := range admitted {
		paths = append(paths, m.route.Forward, m.route.Reverse)
	}
	rtIDR, err := NewIDReserver(ctx, dialer, pool, paths)
	if err != nil {
		for _, m := range admitted {
			m.fail("batch id reserver: %v", err)
		}
		return batchResults(members), savings
	}
	if err := rtIDR.ReserveIDs(ctx); err != nil {
		rtIDR.Close() //nolint:errcheck,gosec
		for _, m := range admitted {
			m.fail("failed to reserve route ids: %v", err)
		}
		return batchResults(members), savings
	}
	defer func() {
		// Tear down only failed members, while the reserver's per-PK clients are still live.
		for _, m := range admitted {
			if m.err != "" {
				m.installed.teardown(ctx, log, rtIDR)
			}
		}
		if pool != nil && countInstalled(members) > 0 {
			rtIDR.ReturnToPool(pool)
			return
		}
		rtIDR.Close() //nolint:errcheck,gosec
	}()

	// Each member pops its own route-ID chain from the shared reserver.
	interRules := make(RulesMap)
	interOwners := make(map[string][]*batchMember)
	live := make([]*batchMember, 0, len(admitted))
	for _, m := range admitted {
		fwdRt, revRt := m.route.ForwardAndReverse()
		fwdRules, revRules, mInter, gErr := GenerateRules(rtIDR, []routing.Route{fwdRt, revRt})
		if gErr != nil {
			m.fail("rule generation: %v", gErr)
			continue
		}
		srcKey, dstKey := m.route.Desc.Src().String(), m.route.Desc.Dst().String()
		if len(fwdRules[srcKey]) == 0 || len(revRules[srcKey]) == 0 ||
			len(fwdRules[dstKey]) == 0 || len(revRules[dstKey]) == 0 {
			m.fail("rule generation: missing edge rules")
			continue
		}
		m.initEdge = routing.EdgeRules{Desc: revRt.Desc, Forward: fwdRules[srcKey][0], Reverse: revRules[srcKey][0]}
		m.respEdge = routing.EdgeRules{Desc: fwdRt.Desc, Forward: fwdRules[dstKey][0], Reverse: revRules[dstKey][0]}
		for addr, rules := range mInter {
			interRules[addr] = append(interRules[addr], rules...)
			interOwners[addr] = append(interOwners[addr], m)
			m.interByAddr[addr] = append(m.interByAddr[addr], rules...)
		}
		live = append(live, m)
	}
	if len(live) == 0 {
		return batchResults(members), savings
	}

	// Savings bookkeeping over the members that actually ran: what this shape
	// would have cost as separate requests, against what it cost as one.
	savings.Issued = distinctBatchHops(live) + len(interRules)
	for _, m := range live {
		savings.Coalesced += distinctHopCount(m.route) + len(m.interByAddr)
	}

	// One AddIntermediaryRules per distinct hop. A refusal fails only the members it carried.
	batchBroadcastIntermediary(ctx, log, rtIDR, interRules, interOwners)

	// Destination edge rules have no merged form, so install per member, concurrently.
	batchInstallDstEdges(ctx, rtIDR, live, dst)

	ok := countInstalled(members)
	log.WithField("routes", len(members)).
		WithField("installed", ok).
		WithField("rpcs_issued", savings.Issued).
		WithField("rpcs_unbatched", savings.Coalesced).
		Info("Batched route setup complete")
	if haveCollector {
		collector.RecordBatch(len(members), ok, savings.Saved())
	}
	return batchResults(members), savings
}

// batchIntermediateBlocked reports an open breaker on the member's forward path, so it alone
// drops out.
func batchIntermediateBlocked(c *setupmetrics.Collector, probes *setupmetrics.ProbeHolder, route routing.BidirectionalRoute) (bool, string) {
	for i, h := range route.Forward {
		if i == len(route.Forward)-1 {
			break // that's the destination, already checked
		}
		if ok, reason := c.AllowIntermediate(h.To, probes); !ok {
			return true, reason
		}
	}
	return false, ""
}

// batchBroadcastIntermediary sends one AddIntermediaryRules per hop, tracking success and
// failure per member.
func batchBroadcastIntermediary(
	ctx context.Context,
	log *logging.Logger,
	rtIDR IDReserver,
	interRules RulesMap,
	owners map[string][]*batchMember,
) {
	if len(interRules) == 0 {
		return
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for addr, rules := range interRules {
		var pk cipher.PubKey
		if err := pk.Set(strings.Split(addr, ":")[0]); err != nil {
			for _, m := range owners[addr] {
				m.fail("bad intermediary address %q: %v", addr, err)
			}
			continue
		}
		wg.Add(1)
		go func(addr string, pk cipher.PubKey, rules []routing.Rule) {
			defer wg.Done()
			// Do not cancel the shared ctx on one failure, or healthy siblings' DMSG streams close.
			ok, err := rtIDR.Client(pk).AddIntermediaryRules(ctx, rules)
			mu.Lock()
			defer mu.Unlock()
			for _, m := range owners[addr] {
				if err != nil || !ok {
					m.fail("intermediary rules on %s: %v", pk, err)
					continue
				}
				m.installed.add(pk, m.interByAddr[addr]...)
			}
		}(addr, pk, rules)
	}
	wg.Wait()
	log.WithField("intermediary_hops", len(interRules)).Debug("Batched intermediary rules broadcast")
}

// batchInstallDstEdges installs each live member's edge rules on the destination,
// concurrently.
func batchInstallDstEdges(ctx context.Context, rtIDR IDReserver, live []*batchMember, dst cipher.PubKey) {
	client := rtIDR.Client(dst)
	if client == nil {
		for _, m := range live {
			m.fail("no router client for destination %s", dst)
		}
		return
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, m := range live {
		if m.err != "" {
			continue
		}
		wg.Add(1)
		go func(m *batchMember) {
			defer wg.Done()
			ok, err := client.AddEdgeRules(ctx, m.respEdge)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || !ok {
				m.fail("destination rules on %s: %v", dst, err)
				return
			}
			m.installed.add(dst, m.respEdge.Forward, m.respEdge.Reverse)
		}(m)
	}
	wg.Wait()
}

// distinctHopCount is how many visors one route touches — what its own
// unbatched setup would have paid in id-reservation RPCs.
func distinctHopCount(route routing.BidirectionalRoute) int {
	seen := make(map[cipher.PubKey]struct{}, 4)
	for _, hops := range [][]routing.Hop{route.Forward, route.Reverse} {
		if len(hops) == 0 {
			continue
		}
		seen[hops[0].From] = struct{}{}
		for _, h := range hops {
			seen[h.To] = struct{}{}
		}
	}
	return len(seen)
}

// distinctBatchHops is how many visors the whole batch touches — what the ONE
// shared reserver pays.
func distinctBatchHops(members []*batchMember) int {
	seen := make(map[cipher.PubKey]struct{}, 4*len(members))
	for _, m := range members {
		for _, hops := range [][]routing.Hop{m.route.Forward, m.route.Reverse} {
			if len(hops) == 0 {
				continue
			}
			seen[hops[0].From] = struct{}{}
			for _, h := range hops {
				seen[h.To] = struct{}{}
			}
		}
	}
	return len(seen)
}

func batchResults(members []*batchMember) []routing.BatchRouteResult {
	out := make([]routing.BatchRouteResult, 0, len(members))
	for _, m := range members {
		out = append(out, m.result())
	}
	return out
}

func countInstalled(members []*batchMember) int {
	n := 0
	for _, m := range members {
		if m.err == "" {
			n++
		}
	}
	return n
}
