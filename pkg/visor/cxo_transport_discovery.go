// Package visor pkg/visor/cxo_transport_discovery.go c3-vis-core
// Serves GetAllTransports from the CXO snapshot. Other calls go to HTTP, since a stale
// single-edge answer can break route setup.
package visor

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/deployment/tpd/routingfeed"
	"github.com/skycoin/skywire/pkg/transport"
)

// cxoAwareTPD overrides GetAllTransports to use CXO first, falling back to the embedded
// client.
type cxoAwareTPD struct {
	transport.DiscoveryClient
	v *Visor
}

// getAllTransportsBase reads TPD's routing feed, returning ErrTPDAllTransportsNotReady until
// it syncs. Acquiring per call lets a burst share one cycle.
func (c *cxoAwareTPD) getAllTransportsBase(_ context.Context) ([]*transport.Entry, error) {
	if c.v != nil {
		if mgr := c.v.CXOSubMgr(); mgr != nil {
			// Pin the routing feed on first use, not at manager build, or every visor would hold the
			// whole transport graph.
			c.v.routingPinOnce.Do(func() { mgr.Pin(FeedTPDRouting) })
			mgr.AcquireFor(TabCLITransports)
			defer mgr.ReleaseFor(TabCLITransports)
			if entries, ok := routingTransports(mgr); ok {
				return entries, nil
			}
		}
	}
	// TPD no longer serves the full list over HTTP, so a miss is a miss.
	return nil, ErrTPDAllTransportsNotReady
}

// routingTransports builds the current transport list with latency and throughput from the
// routing feed, ok false until it syncs.
func routingTransports(mgr *CXOSubscriptionManager) ([]*transport.Entry, bool) {
	r := routingfeed.NewReader()
	mgr.Walk(FeedTPDRouting, routingfeed.Prefix, func(path string, body []byte) bool {
		r.Add(path, body)
		return true
	})
	entries := r.Entries()
	return entries, len(entries) > 0
}

// allTransportsSyncedAtCXO reports when the routing feed last advanced, for route cache
// invalidation. ok false means keep the TTL fallback.
func (c *cxoAwareTPD) allTransportsSyncedAtCXO() (time.Time, bool) {
	if c.v == nil {
		return time.Time{}, false
	}
	mgr := c.v.CXOSubMgr()
	if mgr == nil {
		return time.Time{}, false
	}
	t := mgr.LastSync(FeedTPDRouting)
	return t, !t.IsZero()
}

// wrapDiscoveryClientWithCXO wraps dc with CXO reads, returning dc unchanged when v is nil.
func wrapDiscoveryClientWithCXO(dc transport.DiscoveryClient, v *Visor) transport.DiscoveryClient {
	if v == nil || dc == nil {
		return dc
	}
	return &cxoAwareTPD{DiscoveryClient: dc, v: v}
}

// GetAllTransports merges the network view with the local graph by transport ID, so route
// calculation sees a hypervisor's visors without TPD.
func (c *cxoAwareTPD) GetAllTransports(ctx context.Context) ([]*transport.Entry, error) {
	entries, err := c.getAllTransportsBase(ctx)
	local, _ := c.v.localGraphEntries()
	if err != nil {
		// Without the routing feed the attached visors are still a graph.
		if len(local) > 0 {
			return local, nil
		}
		return nil, err
	}
	return mergeTransportEntries(entries, local), nil
}

// AllTransportsSyncedAt is the later of the CXO sync and local graph version, reported only
// once CXO is primed so the TTL keeps refetching.
func (c *cxoAwareTPD) AllTransportsSyncedAt() (time.Time, bool) {
	ts, ok := c.allTransportsSyncedAtCXO()
	if !ok {
		return time.Time{}, false
	}
	_, localAt := c.v.localGraphEntries()
	return laterTime(ts, localAt), true
}
