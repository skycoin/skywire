// Package visor pkg/visor/hypervisor_attached_graph.go c3-vis-core
// Turns the attached visors' cached Summaries into transport entries for route
// calculation on the hypervisor's visor, without a TPD or route-finder query (#4750).
package visor

import (
	"cmp"
	"crypto/sha256"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// attachedGraphStaleAfter drops a visor not seen for two poll rounds, as its transports
// may be gone.
const attachedGraphStaleAfter = 2 * hypervisorBackgroundPollInterval

// AttachedTransportEntries is the hypervisor's LocalGraphSource, without setup transports
// and deduplicated by ID. The time advances only when the set of IDs changes.
func (hv *Hypervisor) AttachedTransportEntries() ([]*transport.Entry, time.Time) {
	hv.summaryCacheMx.RLock()
	cache := make(map[cipher.PubKey]cachedSummary, len(hv.summaryCache))
	maps.Copy(cache, hv.summaryCache)
	hv.summaryCacheMx.RUnlock()

	entries, sum := attachedEntriesFromSummaries(cache, time.Now())

	hv.attachedGraphMu.Lock()
	if sum != hv.attachedGraphHash {
		hv.attachedGraphHash = sum
		hv.attachedGraphAt = time.Now()
	}
	at := hv.attachedGraphAt
	hv.attachedGraphMu.Unlock()
	return entries, at
}

// attachedEntriesFromSummaries builds the entries from a summary cache
// snapshot and returns them sorted by ID with a hash of the ID set.
func attachedEntriesFromSummaries(cache map[cipher.PubKey]cachedSummary, now time.Time) ([]*transport.Entry, [32]byte) {
	byID := make(map[uuid.UUID]*transport.Entry)
	for _, cs := range cache {
		if cs.sum == nil || cs.sum.Overview == nil || now.Sub(cs.seenAt) > attachedGraphStaleAfter {
			continue
		}
		for _, ts := range cs.sum.Overview.Transports {
			if ts == nil || ts.Setup || ts.Remote == (cipher.PubKey{}) || ts.Local == (cipher.PubKey{}) {
				continue
			}
			id := ts.ID
			if id == (uuid.UUID{}) {
				id = transport.MakeTransportID(ts.Local, ts.Remote, ts.Type)
			}
			if have, ok := byID[id]; ok {
				// The other end already reported it; keep the better metric.
				if have.Latency == 0 && ts.LatencyMS > 0 {
					have.Latency = ts.LatencyMS
				}
				if ts.ThroughputBps > have.ThroughputBps {
					have.ThroughputBps = ts.ThroughputBps
				}
				continue
			}
			e := transport.MakeEntry(ts.Local, ts.Remote, ts.Type, ts.Label)
			e.ID = id
			e.Latency = ts.LatencyMS
			e.ThroughputBps = ts.ThroughputBps
			byID[id] = &e
		}
	}
	entries := make([]*transport.Entry, 0, len(byID))
	for _, e := range byID {
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b *transport.Entry) int {
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
	h := sha256.New()
	for _, e := range entries {
		h.Write(e.ID[:])
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return entries, sum
}
