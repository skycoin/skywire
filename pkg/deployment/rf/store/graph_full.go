// Package store pkg/deployment/rf/store/graph_full.go c3-net-routing
package store

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/transport"
)

// latencyBulkStore is an optional store that returns all transports with latency in one read.
// Only redis TPD has it, so NewFullGraph otherwise uses the latency-free GetAllTransports.
type latencyBulkStore interface {
	GetAllTransportsWithLatency(ctx context.Context, selfTransports bool) ([]*transport.Entry, error)
}

func NewFullGraph(ctx context.Context, s store.Store) (*Graph, error) {
	entries, err := allTransportsForGraph(ctx, s)
	if err != nil {
		return nil, err
	}
	return graphFromEntries(s, entries), nil
}

// allTransportsForGraph does the single bulk read the full graph is built from,
// preferring the latency-overlaid variant when the store supports it.
func allTransportsForGraph(ctx context.Context, s store.Store) ([]*transport.Entry, error) {
	var (
		entries []*transport.Entry
		err     error
	)
	if lb, ok := s.(latencyBulkStore); ok {
		entries, err = lb.GetAllTransportsWithLatency(ctx, false)
	} else {
		entries, err = s.GetAllTransports(ctx, false)
	}
	return transport.Routable(entries), err
}

// graphFromEntries builds the complete graph from a slice of transport entries. NewFullGraph
// and the GraphCache share it.
func graphFromEntries(s store.Store, entries []*transport.Entry) *Graph {
	// Group every transport under BOTH of its edge PKs — each node's connection
	// list is exactly the transports it is an edge of.
	byPK := make(map[cipher.PubKey][]*transport.Entry)
	for _, e := range entries {
		if e == nil {
			continue
		}
		byPK[e.Edges[0]] = append(byPK[e.Edges[0]], e)
		byPK[e.Edges[1]] = append(byPK[e.Edges[1]], e)
	}

	g := &Graph{
		store:   s,
		visited: make(map[cipher.PubKey]*vertex),
		graph:   make(map[cipher.PubKey]*vertex, len(byPK)),
	}

	// One vertex per PK. newVertex keys connections by the other edge, excludes setup transports
	// and keeps the preferred transport of duplicates.
	for pk, tps := range byPK {
		g.graph[pk] = newVertex(pk, tps)
	}

	// Link neighbors to the canonical vertices. A connection whose peer has no
	// vertex is simply not linked (should not happen since we indexed both edges).
	for _, v := range g.graph {
		for neighborPK := range v.connections {
			if nv, ok := g.graph[neighborPK]; ok {
				v.neighbors[neighborPK] = nv
			}
		}
	}

	return g
}
