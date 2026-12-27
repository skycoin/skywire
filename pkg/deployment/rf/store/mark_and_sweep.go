// Package store pkg/deployment/rf/store/mark_and_sweep.go c3-net-routing
package store

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

type vertex struct {
	visited     bool
	edge        cipher.PubKey
	connections map[cipher.PubKey]*transport.Entry
	neighbors   map[cipher.PubKey]*vertex
}

func newVertex(edgeID cipher.PubKey, transports []*transport.Entry) *vertex {
	connections := make(map[cipher.PubKey]*transport.Entry)
	for _, tr := range transports {
		// Exclude "setup" labeled transports — these carry only RSN
		// control-plane traffic and must not be used as hops in data routes.
		if tr.Label == transport.LabelSetup {
			continue
		}
		var neighbourPk cipher.PubKey
		// Check which edge is this node in the transport and add a connection to the other
		// node, it doesn't matter if that node is ourselves or a different one
		if edgeID == tr.Edges[0] {
			neighbourPk = tr.Edges[1]
		} else {
			neighbourPk = tr.Edges[0]
		}
		// Of several transports between the same edges, prefer the lower TypePreference
		// (see tptypes.defaultPreference).
		if existing, ok := connections[neighbourPk]; ok &&
			tptypes.TypePreference(tr.Type) >= tptypes.TypePreference(existing.Type) {
			continue
		}
		connections[neighbourPk] = tr
	}

	return &vertex{
		edge:        edgeID,
		connections: connections,
		visited:     false,
		neighbors:   make(map[cipher.PubKey]*vertex),
	}
}

// Graph represents a visor's connections graph (skywire network)
type Graph struct {
	store   store.Store
	visited map[cipher.PubKey]*vertex
	graph   map[cipher.PubKey]*vertex
	// routeMemo caches GetRouteWeighted results (routeKey to *routeEntry). The graph is immutable
	// and replaced on each rebuild, so no invalidation is needed.
	routeMemo sync.Map
	// landmarks holds the hub route tables (landmark.go), built once per graph via landmarkOnce.
	// It is nil until first use or when the feature is off.
	landmarks    *landmarkTables
	landmarkOnce sync.Once
	// built is landmarks once landmarkOnce has run; inherited is the
	// previous graph's tables, reused while fresh (see ensureLandmarks).
	built     atomic.Pointer[landmarkTables]
	inherited *landmarkTables
}

// NewGraph creates a new Graph accessing given transport store, such Graph is created by exploring
// from rootPK cipher PubKey. Uses MaxGraphDepth for depth limiting.
func NewGraph(ctx context.Context, s store.Store, rootPK cipher.PubKey) (*Graph, error) {
	return NewGraphWithDepth(ctx, s, rootPK, MaxGraphDepth)
}

// NewGraphWithDepth creates a new Graph with an explicit depth limit for exploration.
func NewGraphWithDepth(ctx context.Context, s store.Store, rootPK cipher.PubKey, maxDepth int) (*Graph, error) {
	g := &Graph{
		store:   s,
		visited: make(map[cipher.PubKey]*vertex),
		graph:   make(map[cipher.PubKey]*vertex),
	}

	rootConnections, err := g.store.GetTransportsByEdge(ctx, rootPK)
	if err != nil {
		return nil, err
	}

	rootVertex := newVertex(rootPK, rootConnections)
	err = g.deepFirstSearch(ctx, rootVertex, maxDepth)
	if err != nil {
		return nil, err
	}

	// In the first iteration every vertex in the Graph has been visited
	maps.Copy(g.graph, g.visited)

	g.Sweep()

	return g, nil
}

// MarkAndSweep explores the Graph again from rootPK. It returns the now unreachable nodes pks by comparing
// with the previous Graph
func (g *Graph) MarkAndSweep(ctx context.Context, rootPK cipher.PubKey) ([]cipher.PubKey, error) {
	rootConnections, err := g.store.GetTransportsByEdge(ctx, rootPK)
	if err != nil {
		return nil, err
	}

	rootVertex := newVertex(rootPK, rootConnections)
	err = g.deepFirstSearch(ctx, rootVertex, MaxGraphDepth)
	if err != nil {
		return nil, err
	}

	return g.Sweep(), nil
}

// MaxGraphDepth limits how deep the graph exploration goes from the root.
// This prevents OOM on large networks. Used as default by NewGraph.
var MaxGraphDepth = 10

// deepFirstSearch explores the graph to a depth limit with an explicit stack, to avoid stack
// overflow. Vertices are shared through pending so each PK has one vertex.
func (g *Graph) deepFirstSearch(ctx context.Context, v *vertex, maxDepth int) error {
	type stackItem struct {
		v     *vertex
		depth int
	}

	// pending holds vertices created but not yet visited, so there is only one vertex per PK
	// whatever the exploration order.
	pending := make(map[cipher.PubKey]*vertex)
	pending[v.edge] = v

	stack := []stackItem{{v: v, depth: 0}}

	for len(stack) > 0 {
		select {
		case <-ctx.Done():
			return ErrContextClosed
		default:
		}

		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if _, ok := g.visited[item.v.edge]; ok {
			continue
		}

		item.v.visited = true
		g.visited[item.v.edge] = item.v

		if item.depth >= maxDepth {
			continue
		}

		for _, connection := range item.v.connections {
			var connectionPK cipher.PubKey
			if item.v.edge == connection.Edges[0] {
				connectionPK = connection.Edges[1]
			} else {
				connectionPK = connection.Edges[0]
			}

			if visitedVertex, ok := g.visited[connectionPK]; ok {
				item.v.neighbors[connectionPK] = visitedVertex
			} else if pendingVertex, ok := pending[connectionPK]; ok {
				item.v.neighbors[connectionPK] = pendingVertex
			} else {
				connectionConnections, err := g.store.GetTransportsByEdge(ctx, connectionPK)
				if err != nil {
					return err
				}
				neighbourVertex := newVertex(connectionPK, connectionConnections)
				pending[connectionPK] = neighbourVertex
				item.v.neighbors[connectionPK] = neighbourVertex
				stack = append(stack, stackItem{v: neighbourVertex, depth: item.depth + 1})
			}
		}
	}

	return nil
}

// Sweep checks which nodes cannot be reached in the Graph and prepares for next iteration
func (g *Graph) Sweep() []cipher.PubKey {
	nonReachable := make([]cipher.PubKey, 0)

	// check which nodes are not in the new Graph
	for pk := range g.graph {
		if _, ok := g.visited[pk]; !ok {
			nonReachable = append(nonReachable, pk)
		}
	}

	// copy visited into Graph, prepare for next iteration
	g.graph = make(map[cipher.PubKey]*vertex)
	maps.Copy(g.graph, g.visited)

	g.visited = make(map[cipher.PubKey]*vertex)

	return nonReachable
}

// Size is how many visors the graph holds and how many transports join them.
func (g *Graph) Size() (visors, transports int) {
	for _, v := range g.graph {
		transports += len(v.connections)
	}
	return len(g.graph), transports / 2
}
