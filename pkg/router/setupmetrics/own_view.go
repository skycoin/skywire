// Package setupmetrics pkg/router/setupmetrics/own_view.go c2-net-routing
//
// The caller-scoped /stats view. Non-whitelisted callers see only their own rows of the
// topology data, since who routes to whom is traffic-analysis material.
package setupmetrics

import (
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
)

// pairKey is the map key for per-(source, destination) counters. The separator
// cannot appear in a hex public key, so the two halves are recoverable.
const pairKeySep = "|"

func makePairKey(src, dst string) string { return src + pairKeySep + dst }

func splitPairKey(k string) (src, dst string, ok bool) {
	i := strings.IndexByte(k, pairKeySep[0])
	if i < 0 {
		return "", "", false
	}
	return k[:i], k[i+1:], true
}

// touchPair returns or creates the per-(src,dst) counter. It returns nil for a new key when
// the table, which shares the destination capacity, is full.
func (c *Collector) touchPair(src, dst string) *DestStat {
	if src == "" || dst == "" {
		return nil
	}
	if c.pairs == nil {
		c.pairs = make(map[string]*DestStat, 16)
	}
	k := makePairKey(src, dst)
	if d, ok := c.pairs[k]; ok {
		return d
	}
	if len(c.pairs) >= c.destCapacity {
		return nil
	}
	d := &DestStat{PK: dst}
	c.pairs[k] = d
	return d
}

// SnapshotFor gives whitelisted callers everything and others the aggregate plus their own
// rows. It never reveals others' routes, and a null PK gets the aggregate only.
func (c *Collector) SnapshotFor(caller cipher.PubKey, whitelisted bool) StatsSnapshot {
	snap := c.Snapshot()
	if whitelisted {
		return snap
	}
	// Everyone else: start from the aggregate with the topology removed, then
	// add back the caller's own rows.
	snap.TopDestinations = nil
	snap.TopFailedDestinations = nil
	snap.RecentFailures = nil
	snap.Breakers = nil
	if caller.Null() {
		return snap
	}
	self := caller.Hex()

	c.mu.Lock()
	defer c.mu.Unlock()
	byTotal := make([]DestStat, 0, 8)
	byFailed := make([]DestStat, 0, 8)
	for k, d := range c.pairs {
		src, _, ok := splitPairKey(k)
		if !ok || src != self {
			continue
		}
		row := *d
		// The breaker is per destination, not per pair, and tells the caller that setup to this
		// peer is currently refused.
		if b, ok := c.breakers[row.PK]; ok {
			row.Circuit = string(b.state)
		}
		byTotal = append(byTotal, row)
		if row.Failed > 0 {
			byFailed = append(byFailed, row)
		}
	}
	snap.TopDestinations = sortDestStats(byTotal, false, 10)
	snap.TopFailedDestinations = sortDestStats(byFailed, true, 10)

	for _, ev := range c.recentFailuresLocked() {
		if ev.SrcPK != self {
			continue
		}
		snap.RecentFailures = append(snap.RecentFailures, ev)
	}
	return snap
}
