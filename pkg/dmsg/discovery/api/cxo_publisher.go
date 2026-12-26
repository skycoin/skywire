// Package api pkg/dmsg/discovery/api/cxo_publisher.go c3-net-discovery
//
// CXO publisher for dmsg-discovery's "clients by server" view.
//
// The hypervisor's network visualizer needs to know "which clients
// are currently delegated to each dmsg server" — the same view
// AllClientsByServer / ClientsByServer expose over HTTP. This
// publisher mirrors that as a TreeStore feed.
//
// # Wire shape: one presence leaf per server
//
// Each dmsg server with at least one delegated client has one leaf:
//
//	clients-by-server/<server-pk>        // FrameGzip(v2, empty)
//
// The leaf only says the server has clients; TPD uses that to mark the
// servers hypervisors run for their LAN. It is written when a server gains
// its first client and deleted when it loses its last, so client churn
// does not touch the feed. Version 1 carried every client's entry, and
// each change resent its server's whole list to every visor holding the
// feed, 1.4 TB a day out of prod01. Who is delegated to which server is
// on HTTP (GET /dmsg-discovery/servers/clients and /entry/{pk}).
//
// # Interop
//
// Readers of the version 1 lists (tpviz and the hypervisor's visualizer)
// skip a version 2 leaf, find no entries
// and fall back to HTTP. Server entries (servers/<pk>, serverfeed) and
// leaf paths are unchanged, so the server list and TPD's roles still read
// from the feed.
//
// Server entries are ignored by this publisher — a server PK is the
// path-prefix bucket, not a member of the view.
//
// HTTP-path decoupling: the HTTP register / deregister handlers
// call PublishSetEntry / PublishDelEntry inline. Internally those
// route every mutation through a single buffered-channel worker
// (mirrors SD's pattern) so the HTTP goroutine never blocks on the
// treestore.Publisher mutex — which under load is contended by
// subscriber I/O and can stall register throughput long enough to
// time out visor heartbeats. The per-server client state map is owned
// by that single worker goroutine, so its mutations need no lock.
// Overflow drops are counted; CXO data quality degrades gracefully,
// HTTP stays fast.
package api

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// clientsByServerPresenceVersion frames the per-server leaf, which now only
// marks that the server has delegated clients. Version 1 carried every
// client's entry, and every client's churn resent its server's whole list
// to every subscriber (1.4 TB a day out of prod01). Version 1 readers skip
// this leaf and ask over HTTP.
const clientsByServerPresenceVersion = 2

// presenceLeaf is the body of every per-server leaf.
var presenceLeaf = cxoutils.FrameGzip(clientsByServerPresenceVersion, nil)

// clientsByServerCXOBatchWindow coalesces the publisher's tree mutations before
// it re-encodes + publishes the clients-by-server tree.
//
// Why override the treestore default (1s): publishIfDirty clones AND re-encodes
// the ENTIRE in-memory tree per publish (cloneMemNode / encodeNode / delRoot —
// O(tree size), independent of how many leaves changed). The clients-by-server
// tree spans every delegated (server, client) pair across the whole network, so
// at the 1s default, under the steady register + heartbeat churn there is always
// something dirty and the full tree is re-cloned+encoded every second. That made
// dmsg-discovery GC-bound at ~2.8 cores (observed 2026-06-22: 286% CPU, ~55% in
// scanObject/sweep, ~1.5 TB cumulative alloc under cxo clone/encode).
//
// A larger window does NOT make any single publish more expensive (the encode
// cost is the tree's CURRENT size, not the mutation count since last publish) —
// it just publishes less often. This feed only drives the hypervisor's network
// visualizer, where 30s staleness is imperceptible, so a coarse window cuts the
// whole-tree re-encode frequency ~30x for no meaningful loss. (TPD's CXO
// publishers run 60s; this sits between that and the old 1s.)
const clientsByServerCXOBatchWindow = 30 * time.Second

// clientsByServerKeepRoots keeps about five minutes of Roots, so a subscriber
// whose fill outlasts one publish can still fetch the objects it needs.
const clientsByServerKeepRoots = 10

// clientsByServerFlushWindow coalesces the per-server LEAF re-encode (sort +
// concat + gzip in encodeClientsBatch) the way BatchWindow coalesces the
// whole-tree publish. Without it, flushServers re-gzipped an affected server's
// entire client leaf on EVERY materially-changed entry — so under fleet
// session/delegated-server churn dmsg-discovery burned ~1.6 cores almost entirely
// in flate (53% of CPU, observed 2026-08-29), re-encoding leaves whose bytes the
// treestore's content-addressed Put then coalesced away unpublished. Marking the
// affected servers dirty and re-encoding each at most once per this window
// collapses the redundant gzips; the encode still reflects the latest state at
// flush time, so correctness is unchanged. Kept well under BatchWindow so a
// server's leaf is current in the tree before the 30s publish captures it.
const clientsByServerFlushWindow = 3 * time.Second

// clientsByServerReconcileEvery is how often expired clients leave the feed.
const clientsByServerReconcileEvery = 10 * time.Minute

// publishQueueDepth bounds in-flight publish operations. Sized for
// DMSG-D's expected mutation rate (every client refresh emits one
// SetEntry that fans out to its DelegatedServers list) with
// headroom for a restart thundering herd. Overflow is dropped;
// HTTP path never blocks.
const publishQueueDepth = 4096

// ClientsByServerCXOPublisher mirrors dmsg-discovery's clients-by-
// server view into a CXO TreeStore feed. Started automatically at
// DMSG-D startup whenever DMSG is enabled; the API calls into it
// via SetClientsByServerCXOPublisher.
type ClientsByServerCXOPublisher struct {
	pub *treestore.Publisher
	log *logging.Logger

	events chan func()
	done   chan struct{}
	wg     sync.WaitGroup

	dropped atomic.Uint64 // atomic; incremented on queue overflow

	// state is the live per-server client set: server PK -> client PK -> when
	// it was last set. Worker-only, so it needs no lock.
	state map[cipher.PubKey]map[cipher.PubKey]time.Time

	// servers is the content key each server leaf was last written for. Worker-only.
	servers map[cipher.PubKey]string

	// pendingDirty is the set of servers whose leaf needs re-encoding, drained
	// on the flush ticker (clientsByServerFlushWindow) instead of per-mutation so
	// bursty churn re-gzips each server at most once per window. Worker-only.
	pendingDirty map[cipher.PubKey]struct{}

	// present is the set of servers whose presence leaf is published. Worker-only.
	present map[cipher.PubKey]bool

	mu        sync.Mutex
	lastError error
}

// StartClientsByServerCXOPublisher constructs the publisher backed by
// the given dmsg client and DMSG-D secret key. The publisher's
// allowlist is open — the underlying HTTP routes are public reads,
// so the CXO mirror inherits that. Returns nil + error if the
// publisher can't be created (no dmsg client, listener bind failure,
// etc.); callers log and continue without it (HTTP path stays the
// source of truth).
func StartClientsByServerCXOPublisher(dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*ClientsByServerCXOPublisher, error) {
	log := logging.MustGetLogger("dmsgd-cxo-clients-pub")

	pub, err := treestore.NewWithDMSG(dmsgC, sk, treestore.PubConfig{
		Logger:      log,
		InMemoryDB:  true, // recomputed from redis on every mutation
		DmsgPort:    skyenv.DmsgDMSGDClientsByServerCXOPort,
		KeepRoots:   clientsByServerKeepRoots,
		BatchWindow: clientsByServerCXOBatchWindow, // coarse: this feed only drives network-viz; avoids per-second whole-tree re-encode (see const doc)
	})
	if err != nil {
		return nil, err
	}
	pub.SetAllowlist(nil)

	p := &ClientsByServerCXOPublisher{
		pub:          pub,
		log:          log,
		events:       make(chan func(), publishQueueDepth),
		done:         make(chan struct{}),
		state:        make(map[cipher.PubKey]map[cipher.PubKey]time.Time),
		servers:      make(map[cipher.PubKey]string),
		pendingDirty: make(map[cipher.PubKey]struct{}),
		present:      make(map[cipher.PubKey]bool),
	}
	p.wg.Add(1)
	go p.run()

	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgDMSGDClientsByServerCXOPort).
			Info("CXO clients-by-server publisher running")
	}
	return p, nil
}

// run drains the publish queue serially. Single worker preserves
// happens-before order between mutations for the same path. When
// the underlying treestore mutex is contended by subscriber I/O the
// worker slows down and callers see drops at submit time — but the
// HTTP goroutine never blocks on the mutex.
func (p *ClientsByServerCXOPublisher) run() {
	defer p.wg.Done()
	ticker := time.NewTicker(clientsByServerFlushWindow)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			p.flushDirty() // best-effort final flush of pending re-encodes
			return
		case fn := <-p.events:
			fn()
		case <-ticker.C:
			p.flushDirty()
		}
	}
}

// flushDirty re-encodes + Puts the leaves of every server accumulated in
// pendingDirty since the last flush, then clears the set. Worker-only; called on
// the flush ticker (and once more on close). Coalescing the encode here instead
// of per-mutation is what removes the redundant gzip storm (see
// clientsByServerFlushWindow).
func (p *ClientsByServerCXOPublisher) flushDirty() {
	if len(p.pendingDirty) == 0 {
		return
	}
	dirty := p.pendingDirty
	p.pendingDirty = make(map[cipher.PubKey]struct{})
	p.flushServers(dirty)
}

// markDirty records that each server's leaf needs re-encoding on the next flush
// tick. Worker-only (called from the submitted mutation closures).
func (p *ClientsByServerCXOPublisher) markDirty(dirty map[cipher.PubKey]struct{}) {
	for srv := range dirty {
		p.pendingDirty[srv] = struct{}{}
	}
}

// submit enqueues a publish operation. Non-blocking: drops on
// overflow and bumps the counter so the operator can spot a
// sustained backlog via LastError + structured logs.
func (p *ClientsByServerCXOPublisher) submit(fn func()) {
	select {
	case p.events <- fn:
	default:
		dropped := p.dropped.Add(1)
		if dropped&(dropped-1) == 0 {
			p.log.WithField("dropped_total", dropped).
				Warn("CXO publish queue full; dropping mirror event")
		}
	}
}

// FeedPK returns the publisher's feed PK (DMSG-D's own PK).
func (p *ClientsByServerCXOPublisher) FeedPK() cipher.PubKey { return p.pub.Feed() }

// Dropped returns the cumulative count of dropped publish
// operations. Exposed for /health-style introspection.
func (p *ClientsByServerCXOPublisher) Dropped() uint64 {
	if p == nil {
		return 0
	}
	return p.dropped.Load()
}

// Close stops the worker goroutine and the underlying publisher.
// Pending events at the moment of Close are discarded. Safe to
// call multiple times.
func (p *ClientsByServerCXOPublisher) Close() error {
	if p == nil || p.pub == nil {
		return nil
	}
	select {
	case <-p.done:
		// already closed
	default:
		close(p.done)
	}
	p.wg.Wait()
	return p.pub.Close()
}

// PublishSetEntry mirrors a set/update of a client entry. Updates the
// worker's per-server client state — adding the client to every server
// in the new DelegatedServers list, removing it from any server it left
// (compared to old) — and re-encodes each affected server's batched
// leaf. Does nothing for server entries (they're path buckets here, not
// members) or for client entries with empty DelegatedServers (the client
// is absent from every server's leaf, which is exactly a deregistration).
// Non-blocking: the diff and JSON encode of the entry happen on the
// caller's goroutine; the state mutation + per-server re-encode/Put runs
// on the worker.
func (p *ClientsByServerCXOPublisher) PublishSetEntry(oldEntry, newEntry *disc.Entry) {
	if p == nil || p.pub == nil || newEntry == nil || newEntry.Client == nil {
		return
	}
	clientPK := newEntry.Static
	newServers := pkSet(newEntry.Client.DelegatedServers)
	oldServers := map[cipher.PubKey]struct{}{}
	if oldEntry != nil && oldEntry.Client != nil {
		oldServers = pkSet(oldEntry.Client.DelegatedServers)
	}

	// Heartbeat short-circuit. clients-by-server subscribers consume
	// (server, client) membership; Sequence/Timestamp/Signature bumps
	// on otherwise-unchanged entries don't change that view. Under
	// prod heartbeat load (~160 POST /entry/ per second observed
	// 2026-05-19) re-publishing every refresh pegged dmsg-discovery
	// at one full CPU core (13537 cpu-sec over 13309 wall-sec since
	// startup, with 89% of inuse heap under
	// Refs.AppendValues -> encoder.Serialize). Skipping when the
	// materially-visible content is unchanged keeps the leaf set
	// stable while removing the dominant publish work.
	if oldEntry != nil && entryContentEqual(oldEntry, newEntry) {
		return
	}

	p.submit(func() {
		dirty := make(map[cipher.PubKey]struct{}, len(newServers)+len(oldServers))
		// Add / refresh the client under every server in the new list.
		for srv := range newServers {
			p.stateSet(srv, clientPK)
			dirty[srv] = struct{}{}
		}
		// Remove the client from every server it left.
		for srv := range oldServers {
			if _, kept := newServers[srv]; kept {
				continue
			}
			p.stateDel(srv, clientPK)
			dirty[srv] = struct{}{}
		}
		p.markDirty(dirty)
	})
}

// PublishDelEntry mirrors a full client-entry delete: removes the client
// from every server it was delegated to and re-encodes those servers'
// batched leaves. oldEntry is the entry being deleted (caller fetches it
// from store before the DelEntry call). The client's absence from a
// server's leaf IS the deregistration signal — there is no tombstone
// leaf (see the package docstring). Non-blocking.
func (p *ClientsByServerCXOPublisher) PublishDelEntry(oldEntry *disc.Entry) {
	if p == nil || p.pub == nil || oldEntry == nil || oldEntry.Client == nil {
		return
	}
	clientPK := oldEntry.Static
	servers := pkSet(oldEntry.Client.DelegatedServers)
	if len(servers) == 0 {
		return
	}
	p.submit(func() {
		dirty := make(map[cipher.PubKey]struct{}, len(servers))
		for srv := range servers {
			p.stateDel(srv, clientPK)
			dirty[srv] = struct{}{}
		}
		p.markDirty(dirty)
	})
}

// Reconcile makes the feed match entries, which the store held at readAt.
// Entries that expire there are never deleted through the API.
func (p *ClientsByServerCXOPublisher) Reconcile(entries []*disc.Entry, readAt time.Time) {
	if p == nil || p.pub == nil {
		return
	}
	stored := make(map[cipher.PubKey]map[cipher.PubKey]struct{})
	for _, e := range entries {
		if e == nil || e.Client == nil {
			continue
		}
		for _, srv := range e.Client.DelegatedServers {
			if stored[srv] == nil {
				stored[srv] = make(map[cipher.PubKey]struct{})
			}
			stored[srv][e.Static] = struct{}{}
		}
	}
	p.submit(func() { p.reconcile(stored, readAt) })
}

// reconcile is the worker's part of Reconcile. A client set after readAt stays.
func (p *ClientsByServerCXOPublisher) reconcile(stored map[cipher.PubKey]map[cipher.PubKey]struct{}, readAt time.Time) {
	dirty := make(map[cipher.PubKey]struct{})
	for srv, clients := range p.state {
		for client, setAt := range clients {
			if _, ok := stored[srv][client]; !ok && setAt.Before(readAt) {
				delete(clients, client)
				dirty[srv] = struct{}{}
			}
		}
	}
	for srv, clients := range stored {
		for client := range clients {
			if _, ok := p.state[srv][client]; !ok {
				p.stateSet(srv, client)
				dirty[srv] = struct{}{}
			}
		}
	}
	p.markDirty(dirty)
}

// stateSet records clientPK under serverPK. Worker-only.
func (p *ClientsByServerCXOPublisher) stateSet(serverPK, clientPK cipher.PubKey) {
	clients := p.state[serverPK]
	if clients == nil {
		clients = make(map[cipher.PubKey]time.Time)
		p.state[serverPK] = clients
	}
	clients[clientPK] = time.Now()
}

// stateDel removes clientPK from serverPK's set. Worker-only.
func (p *ClientsByServerCXOPublisher) stateDel(serverPK, clientPK cipher.PubKey) {
	if clients := p.state[serverPK]; clients != nil {
		delete(clients, clientPK)
	}
}

// flushServers Puts the presence leaf for each dirty server that has gained
// its first delegated client, and Deletes it (dropping the server from state)
// when the server has none left. Worker-only.
func (p *ClientsByServerCXOPublisher) flushServers(dirty map[cipher.PubKey]struct{}) {
	for srv := range dirty {
		clients := p.state[srv]
		path := batchLeafPath(srv)
		if len(clients) == 0 {
			delete(p.state, srv)
			delete(p.present, srv)
			if err := p.pub.Delete(path); err != nil {
				p.log.WithError(err).WithField("path", path).
					Debug("Failed to delete emptied clients-by-server leaf")
			}
			continue
		}
		if p.present[srv] {
			continue
		}
		if err := p.pub.Put(path, presenceLeaf); err != nil {
			p.log.WithError(err).WithField("path", path).Debug("Failed to publish clients-by-server presence leaf")
			p.recordError(err)
			continue
		}
		p.present[srv] = true
	}
}

func (p *ClientsByServerCXOPublisher) recordError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastError = err
}

// LastError returns the most recent publish error, or nil.
func (p *ClientsByServerCXOPublisher) LastError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastError
}

// BatchLeafPath is exported so subscribers can reconstruct the batched
// per-server leaf path without duplicating the format string.
func BatchLeafPath(serverPK cipher.PubKey) string { return batchLeafPath(serverPK) }

func batchLeafPath(serverPK cipher.PubKey) string {
	return fmt.Sprintf("clients-by-server/%s", serverPK.Hex())
}

// pkSet builds a set-of-PK from a slice; small helper to avoid
// repeated O(N²) membership tests in the diff loops above.
func pkSet(pks []cipher.PubKey) map[cipher.PubKey]struct{} {
	out := make(map[cipher.PubKey]struct{}, len(pks))
	for _, pk := range pks {
		out[pk] = struct{}{}
	}
	return out
}

// entryContentEqual reports whether two entries are identical from
// the clients-by-server view's perspective. Deliberately excludes
// Sequence, Timestamp, and Signature because those bump on every
// heartbeat re-signature without changing the delegated-server
// membership that subscribers consume.
func entryContentEqual(a, b *disc.Entry) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Version != b.Version || a.ClientType != b.ClientType || a.Protocol != b.Protocol {
		return false
	}
	if a.Static != b.Static {
		return false
	}
	if (a.Client == nil) != (b.Client == nil) {
		return false
	}
	if a.Client != nil {
		if len(a.Client.DelegatedServers) != len(b.Client.DelegatedServers) {
			return false
		}
		set := pkSet(a.Client.DelegatedServers)
		for _, pk := range b.Client.DelegatedServers {
			if _, ok := set[pk]; !ok {
				return false
			}
		}
	}
	return true
}
