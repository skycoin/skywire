// Package store pkg/deployment/rf/store/finder.go c3-net-routing
package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

var (
	//ErrNoRoute no route to destination
	ErrNoRoute = errors.New("no route to destination")
	//ErrContextClosed context closed or timed out
	ErrContextClosed = errors.New("context closed or timed out")
	//ErrRouteNotFound route not found
	ErrRouteNotFound = errors.New("route not found")
)

// GetRoute returns up to number loop-free routes within [minLen, maxLen], fewest hops
// first. StreamRoutes is the streaming form.
func (g *Graph) GetRoute(ctx context.Context, source, destination cipher.PubKey, minLen, maxLen, number int) ([]routing.Route, error) {
	if number <= 0 {
		number = 1
	}
	routes := make([]routing.Route, 0, number)
	err := g.StreamRoutes(ctx, source, destination, minLen, maxLen, func(r routing.Route) bool {
		routes = append(routes, r)
		return len(routes) < number
	})
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return nil, ErrRouteNotFound
	}
	return routes, nil
}

// HopLatencyPenaltyMS is assumed for unmeasured transports, so missing data is never
// free and all-unmeasured routes rank by hop count.
const HopLatencyPenaltyMS = 500.0

// routeLatency sums each hop's latency in ms, using HopLatencyPenaltyMS if unmeasured.
func (g *Graph) routeLatency(r routing.Route) float64 {
	var total float64
	for _, h := range r.Hops {
		v, ok := g.graph[h.From]
		if !ok {
			total += HopLatencyPenaltyMS
			continue
		}
		conn, ok := v.connections[h.To]
		if !ok || conn.Latency <= 0 {
			total += HopLatencyPenaltyMS
			continue
		}
		total += conn.Latency
	}
	return total
}

// routeKey identifies a memoized GetRouteWeighted result on a Graph. It is usable as a
// map key.
type routeKey struct {
	source, destination cipher.PubKey
	minLen, maxLen      int
	number              int
	byLatency           bool
}

// routeEntry is a once-computed cache slot. The result is immutable and shared read-only.
type routeEntry struct {
	once   sync.Once
	routes []routing.Route
	err    error
}

// sharedSearchTimeout bounds a search that several callers may wait for.
const sharedSearchTimeout = 30 * time.Second

// GetRouteWeighted returns routes by latency if byLatency, else hops, memoized per Graph.
// Failures are not cached. Callers must not modify the returned slice.
func (g *Graph) GetRouteWeighted(ctx context.Context, source, destination cipher.PubKey, minLen, maxLen, number int, byLatency bool) ([]routing.Route, error) {
	if number <= 0 {
		number = 1
	}
	if ctx.Err() != nil {
		return nil, ErrContextClosed
	}
	key := routeKey{source, destination, minLen, maxLen, number, byLatency}
	ei, _ := g.routeMemo.LoadOrStore(key, &routeEntry{})
	e := ei.(*routeEntry)
	e.once.Do(func() {
		// Others may wait for this search, so it goes on when the caller leaves.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedSearchTimeout)
		defer cancel()
		e.routes, e.err = g.computeRouteWeighted(ctx, source, destination, minLen, maxLen, number, byLatency)
		if e.err != nil {
			// Do not cache failures, as a later try may succeed. Waiters on this once get the error.
			g.routeMemo.Delete(key)
		}
	})
	return e.routes, e.err
}

// computeRouteWeighted is the uncached search behind GetRouteWeighted.
func (g *Graph) computeRouteWeighted(ctx context.Context, source, destination cipher.PubKey, minLen, maxLen, number int, byLatency bool) ([]routing.Route, error) {
	if !byLatency {
		return g.GetRoute(ctx, source, destination, minLen, maxLen, number)
	}

	// Landmark routing composes expensive far pairs as src->hub->dst. ok=false falls through
	// to the exhaustive BFS (see landmark.go).
	if landmarkRouting() {
		if routes, ok := g.routesLandmarkHybrid(ctx, source, destination, minLen, maxLen, number); ok {
			return routes, nil
		}
	}

	// Pool more than number so a later but faster path can win, bounded to limit the sort.
	poolCap := min(max(number*32, 128), 2048)

	type scored struct {
		route   routing.Route
		latency float64
	}
	pool := make([]scored, 0, poolCap)
	err := g.StreamRoutes(ctx, source, destination, minLen, maxLen, func(r routing.Route) bool {
		pool = append(pool, scored{route: r, latency: g.routeLatency(r)})
		return len(pool) < poolCap
	})
	if err != nil {
		return nil, err
	}
	if len(pool) == 0 {
		return nil, ErrRouteNotFound
	}

	slices.SortStableFunc(pool, func(a, b scored) int {
		return cmp.Compare(a.latency, b.latency)
	})

	out := make([]routing.Route, 0, number)
	for i := 0; i < len(pool) && i < number; i++ {
		out = append(out, pool[i].route)
	}
	return out, nil
}

// DefaultMaxBFSQueue is the queue cap when StreamRoutesWithCap gets none, small enough
// not to OOM a CLI or visor on dense graphs.
const DefaultMaxBFSQueue = 200000

// StreamRoutes yields each valid path to onRoute as BFS finds it, until onRoute returns
// false. It uses the default queue cap.
func (g *Graph) StreamRoutes(ctx context.Context, source, destination cipher.PubKey, minLen, maxLen int, onRoute func(routing.Route) bool) error {
	return g.StreamRoutesWithCap(ctx, source, destination, minLen, maxLen, DefaultMaxBFSQueue, onRoute)
}

// StreamRoutesWithCap yields paths shortest first. queueCap <= 0 is unbounded and can
// OOM. At the cap new branches are dropped while queued paths still drain.
func (g *Graph) StreamRoutesWithCap(ctx context.Context, source, destination cipher.PubKey, minLen, maxLen, queueCap int, onRoute func(routing.Route) bool) error {
	sourceVertex, ok := g.graph[source]
	if !ok {
		return ErrNoRoute
	}
	destinationVertex, ok := g.graph[destination]
	if !ok {
		return ErrNoRoute
	}

	// Parent-pointer BFS shares ancestors, avoiding a path copy per neighbor that dominated
	// GC time. The full path is built only when a route is emitted.
	queue := []*bfsItem{{current: sourceVertex, hops: 0}}
	emitted := 0
	queueCapHit := false

	for len(queue) > 0 {
		select {
		case <-ctx.Done():
			return ErrContextClosed
		default:
		}

		item := queue[0]
		queue = queue[1:]

		if item.current == destinationVertex {
			if item.hops >= minLen && item.hops <= maxLen {
				route, err := buildRoute(pathFromItem(item))
				if err != nil {
					return err
				}
				if !onRoute(route) {
					return nil
				}
				emitted++
			}
			continue
		}

		if item.hops >= maxLen {
			continue
		}

		for _, neighbor := range item.current.neighbors {
			if itemPathContains(item, neighbor) {
				continue // avoid cycles
			}

			// DMSG transports may only be the last hop. Two dmsg hops could loop through one dmsg
			// server, which cannot be detected at build time.
			if conn, ok := item.current.connections[neighbor.edge]; ok &&
				conn.Type == tptypes.DMSG && neighbor != destinationVertex {
				continue
			}

			// At the cap stop pushing but drain the rest. The flag is sticky to avoid oscillating.
			if queueCap > 0 && len(queue) >= queueCap {
				queueCapHit = true
				break
			}

			queue = append(queue, &bfsItem{
				current: neighbor,
				parent:  item,
				hops:    item.hops + 1,
			})
		}
	}

	if emitted == 0 {
		if queueCapHit {
			return fmt.Errorf("BFS queue cap (%d) hit before any route found; try lower --max", queueCap)
		}
		return ErrRouteNotFound
	}
	return nil
}

// bfsItem is a BFS frontier node, a vertex plus a pointer to where it was reached from,
// so ancestors are shared rather than copied.
type bfsItem struct {
	current *vertex
	parent  *bfsItem
	hops    int
}

// itemPathContains reports whether v already lies on the path source→it (walked
// via parent pointers). This is the cycle check; it is O(hops) and allocation-free.
func itemPathContains(it *bfsItem, v *vertex) bool {
	for p := it; p != nil; p = p.parent {
		if p.current == v {
			return true
		}
	}
	return false
}

// pathFromItem builds the source-to-item path, root first, with it.hops the item's index.
// Call it only when a route is emitted.
func pathFromItem(it *bfsItem) []*vertex {
	path := make([]*vertex, it.hops+1)
	for p := it; p != nil; p = p.parent {
		path[p.hops] = p.current
	}
	return path
}

// buildRoute converts a vertex path into a routing.Route by looking up
// the edge transports between consecutive hops.
func buildRoute(path []*vertex) (routing.Route, error) {
	var route routing.Route
	if len(path) > 1 {
		route.Hops = make([]routing.Hop, 0, len(path)-1) // append growth left up to 3 spare hops per route
	}
	for i := 0; i < len(path)-1; i++ {
		from := path[i]
		to := path[i+1]
		conn, ok := from.connections[to.edge]
		if !ok {
			return routing.Route{}, errors.New("connection not found between vertices")
		}
		route.Hops = append(route.Hops, routing.Hop{
			From:          from.edge,
			To:            to.edge,
			TpID:          conn.ID,
			Latency:       conn.Latency, // measured per-edge latency (ms); 0 if unmeasured
			Type:          string(conn.Type),
			ThroughputBps: conn.ThroughputBps,
		})
	}
	return route, nil
}
