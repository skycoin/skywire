// Package router pkg/router/local_route_bfs.go c2-net-routing
//
// The BFS behind calculateLocalRoutes' multi-hop fallback. It is the router's most expensive
// per-dial work (~16k edges), so it is separate and benchmarked.
package router

import (
	"hash/fnv"
	"sort"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// localTpRef is one usable first-hop transport of the local visor, flattened
// out of the transport manager so the BFS never touches manager locks.
type localTpRef struct {
	id       uuid.UUID
	remotePK cipher.PubKey
	tpType   string
}

// localTpsByTypePref orders first-hop transports with direct types before DMSG, as a
// concrete sort.Interface to avoid reflect overhead.
type localTpsByTypePref []localTpRef

func (s localTpsByTypePref) Len() int      { return len(s) }
func (s localTpsByTypePref) Swap(i, j int) { s[i], s[j] = s[j], s[i] }
func (s localTpsByTypePref) Less(i, j int) bool {
	return tptypes.TypePreference(tptypes.Type(s[i].tpType)) <
		tptypes.TypePreference(tptypes.Type(s[j].tpType))
}

// localTpSignature hashes the transport ID set independently of order, since WalkTransports
// order is random and would reset the route memo.
func localTpSignature(localTps []localTpRef) uint64 {
	var sum uint64
	for i := range localTps {
		h := fnv.New64a()
		id := localTps[i].id
		_, _ = h.Write(id[:])
		sum += h.Sum64()
	}
	return sum ^ (uint64(len(localTps)) * 0x9E3779B97F4A7C15)
}

// localBFSGraph is the read-only graph and per-transport metrics from one tpdSnapshot.
type localBFSGraph struct {
	byEdge         map[cipher.PubKey][]*transport.Entry
	latencyByID    map[uuid.UUID]float64
	typeByID       map[uuid.UUID]string
	throughputByID map[uuid.UUID]float64
}

// bfsNodesByPK orders frontier nodes by PK. A concrete sort.Interface, since the reflect
// swapper showed up in wasm profiles.
type bfsNodesByPK []bfsNode

func (s bfsNodesByPK) Len() int           { return len(s) }
func (s bfsNodesByPK) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s bfsNodesByPK) Less(i, j int) bool { return pkLess(s[i].pk, s[j].pk) }

// bfsNode stores only its parent index and one hop. Storing whole paths per node allocated
// so much that GC starved the wasm visor.
type bfsNode struct {
	pk     cipher.PubKey
	tpID   uuid.UUID
	parent int32
	self   int32
}

// bfsArena holds every node so parent chains stay addressable. src is where every chain
// ends.
type bfsArena struct {
	nodes []bfsNode
	src   cipher.PubKey
}

// add appends n and returns it with its index set. int32 keeps bfsNode small and cannot
// overflow in practice.
func (a *bfsArena) add(n bfsNode) bfsNode {
	n.self = int32(len(a.nodes)) //nolint:gosec // see doc comment: bounded far below 2^31
	a.nodes = append(a.nodes, n)
	return n
}

// materializePath walks n's parent chain back to the seed and returns the
// forward hop list in src→dst order.
func (a *bfsArena) materializePath(n bfsNode, depth int) []routing.Hop {
	path := make([]routing.Hop, depth)
	cur := n
	for i := depth - 1; i >= 0; i-- {
		from := a.src
		if cur.parent >= 0 {
			from = a.nodes[cur.parent].pk
		}
		path[i] = routing.Hop{TpID: cur.tpID, From: from, To: cur.pk}
		if cur.parent < 0 {
			break
		}
		cur = a.nodes[cur.parent]
	}
	return path
}

// pkInChain reports whether pk is already on n's path, for per-path loop prevention.
func (a *bfsArena) pkInChain(pk cipher.PubKey, n bfsNode) bool {
	cur := n
	for {
		if cur.pk == pk {
			return true
		}
		if cur.parent < 0 {
			return a.src == pk
		}
		cur = a.nodes[cur.parent]
	}
}

// expandKey is a (node, depth) pair in the already-expanded set.
type expandKey struct {
	pk    cipher.PubKey
	depth int
}

// localRouteBFS finds the shortest src to dst path within [minHops, maxHops], deterministic
// with latency tiebreak and no DMSG hops. ok=false means none.
func localRouteBFS(
	src, dst cipher.PubKey,
	localTps []localTpRef,
	g localBFSGraph,
	excludeIntermediates map[cipher.PubKey]struct{},
	minHops, maxHops int,
) (path []routing.Hop, level int, ok bool) {
	arena := &bfsArena{src: src}

	// Sorted seeds for determinism. DMSG seeds are dropped, since a multihop route could cross
	// one dmsg server repeatedly without detection.
	seed := make([]bfsNode, 0, len(localTps))
	for _, tp := range localTps {
		if tp.tpType == "dmsg" {
			continue
		}
		if _, hit := excludeIntermediates[tp.remotePK]; hit {
			continue
		}
		seed = append(seed, arena.add(bfsNode{
			pk:     tp.remotePK,
			tpID:   tp.id,
			parent: -1,
		}))
	}
	sort.Stable(bfsNodesByPK(seed))

	// Expand each (pk, depth) once, keeping the BFS linear rather than exponential.
	expandedAtDepth := make(map[expandKey]struct{})

	// Prebuilt per-transport latency lookups, used to rank dst hits at the same level.
	latencyFor := func(id uuid.UUID) float64 { return g.latencyByID[id] }
	typeFor := func(id uuid.UUID) string { return g.typeByID[id] }
	throughputFor := func(id uuid.UUID) float64 { return g.throughputByID[id] }

	queue := seed
	// Only the first copy of a PK per depth is queued. Copies of dst are kept to rank paths.
	queuedNext := make(map[cipher.PubKey]struct{})
	var nextQueue, children []bfsNode
	var dstHits []bfsNode
	for level = 1; level <= maxHops && len(queue) > 0; level++ {
		nextQueue = nextQueue[:0]
		clear(queuedNext)
		// Collect all dst hits at this level and pick the lowest latency, since first-hit order by
		// PK chose distant intermediates.
		dstHits = dstHits[:0]
		for _, node := range queue {
			// Did we reach the destination at an acceptable depth?
			if node.pk == dst && level >= minHops {
				dstHits = append(dstHits, node)
				continue
			}
			// Stop expanding nodes already at maxHops — children would
			// exceed the cap.
			if level >= maxHops {
				continue
			}
			// Skip excluded intermediates (DisjointMux).
			if _, hit := excludeIntermediates[node.pk]; hit {
				continue
			}
			// Not a global visited check, which would block the node at other depths.
			ek := expandKey{pk: node.pk, depth: level}
			if _, done := expandedAtDepth[ek]; done {
				continue
			}
			expandedAtDepth[ek] = struct{}{}
			// Every transport to a new neighbor is a candidate, sorted by PK for determinism.
			entries := g.byEdge[node.pk]
			children = children[:0]
			for _, entry := range entries {
				if entry == nil {
					continue
				}
				if entry.Type == tptypes.DMSG {
					continue
				}
				nextPK := entry.RemoteEdge(node.pk)
				// Loop check per path, since the same node may be in other paths.
				if arena.pkInChain(nextPK, node) {
					continue
				}
				if nextPK != dst {
					if _, dup := queuedNext[nextPK]; dup {
						continue
					}
					queuedNext[nextPK] = struct{}{}
				}
				children = append(children, arena.add(bfsNode{
					pk:     nextPK,
					tpID:   entry.ID,
					parent: node.self,
				}))
			}
			sort.Stable(bfsNodesByPK(children))
			nextQueue = append(nextQueue, children...)
		}
		// Return the best dst hit at this level. Shorter paths beat longer ones and the score only
		// breaks ties.
		if len(dstHits) > 0 {
			best := arena.materializePath(dstHits[0], level)
			bestScore := pathLatencyScore(best, latencyFor, typeFor, throughputFor)
			for _, n := range dstHits[1:] {
				p := arena.materializePath(n, level)
				if s := pathLatencyScore(p, latencyFor, typeFor, throughputFor); s < bestScore {
					best = p
					bestScore = s
				}
			}
			return best, level, true
		}
		// Swap rather than copy: nextQueue is truncated at the top of the next
		// iteration, so the two frontier buffers just alternate.
		queue, nextQueue = nextQueue, queue
	}

	return nil, 0, false
}
