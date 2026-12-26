// Package setupmetrics pkg/router/setupmetrics/kinds.go c2-net-routing
//
// Counts which setup path (single, batch, cascade sign) each request took, the batch sizes,
// and the per-hop RPCs that batching saved.
package setupmetrics

import "maps"

// SetupKind names a route-setup path. Values are lowercase-snake so they render
// as JSON object keys.
type SetupKind string

// The setup paths a request can take.
const (
	// SetupKindSingle is one BidirectionalRoute per DialRouteGroup request —
	// the legacy path, and what the live deployment uses today.
	SetupKindSingle SetupKind = "single"
	// SetupKindBatch is one DialRouteGroupBatch carrying N routes to one
	// destination, with the per-hop work coalesced.
	SetupKindBatch SetupKind = "batch"
	// SetupKindCascadeSign is the source-driven cascade, where the node only signs and the source
	// injects. It is counted once per signing request pair.
	SetupKindCascadeSign SetupKind = "cascade_sign"
)

// BatchStats is the batched-path summary. It is present with zeroes even without batches, so
// "no client negotiated batching" differs from an older build.
type BatchStats struct {
	// Batches is how many batched requests were handled.
	Batches uint64 `json:"batches"`
	// Routes is the total number of routes those batches carried.
	Routes uint64 `json:"routes"`
	// Installed is how many of those routes came back installed — a batch
	// returns per-route results and partial success is normal.
	Installed uint64 `json:"installed"`
	// RoutesPerBatch is a histogram of batch sizes: routes-in-the-batch →
	// number of batches of that size.
	RoutesPerBatch map[int]uint64 `json:"routes_per_batch"`
	// PerHopRPCsSaved totals the id-reservation and intermediary-install RPCs that batching
	// avoided because one call covered several routes.
	PerHopRPCsSaved uint64 `json:"per_hop_rpcs_saved"`
}

// RecordSetupKind counts one request against a setup path. routes is the number of routes
// it carried (1 for single and cascade sign).
func (c *Collector) RecordSetupKind(kind SetupKind, routes int) {
	if routes <= 0 {
		routes = 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.requestsByKind == nil {
		c.requestsByKind = make(map[SetupKind]uint64, 3)
		c.routesByKind = make(map[SetupKind]uint64, 3)
	}
	c.requestsByKind[kind]++
	c.routesByKind[kind] += uint64(routes) //nolint:gosec // bounded by MaxBatchRoutes
}

// RecordBatch records one completed batch: how many routes it carried, how many
// installed, and how many per-hop RPCs the coalescing saved.
func (c *Collector) RecordBatch(routes, installed, rpcsSaved int) {
	if routes <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.routesPerBatch == nil {
		c.routesPerBatch = make(map[int]uint64, 8)
	}
	c.batches++
	c.batchRoutes += uint64(routes)       //nolint:gosec // bounded by MaxBatchRoutes
	c.batchInstalled += uint64(installed) //nolint:gosec // bounded by routes
	c.routesPerBatch[routes]++
	if rpcsSaved > 0 {
		c.perHopRPCsSaved += uint64(rpcsSaved) //nolint:gosec // bounded by the batch's hop count
	}
}

// batchStatsLocked copies the batched-path summary out for Snapshot.
func (c *Collector) batchStatsLocked() BatchStats {
	s := BatchStats{
		Batches:         c.batches,
		Routes:          c.batchRoutes,
		Installed:       c.batchInstalled,
		PerHopRPCsSaved: c.perHopRPCsSaved,
		RoutesPerBatch:  make(map[int]uint64, len(c.routesPerBatch)),
	}
	maps.Copy(s.RoutesPerBatch, c.routesPerBatch)
	return s
}

// kindCountsLocked copies the per-kind request and route counters out.
func (c *Collector) kindCountsLocked() (requests, routes map[SetupKind]uint64) {
	requests = make(map[SetupKind]uint64, len(c.requestsByKind))
	routes = make(map[SetupKind]uint64, len(c.routesByKind))
	maps.Copy(requests, c.requestsByKind)
	maps.Copy(routes, c.routesByKind)
	return requests, routes
}
