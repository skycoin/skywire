// Package api pkg/dmsg/discovery/api/cxo_publisher.go c3-net-discovery
//
// CXO publisher with one presence leaf per server that has clients. A single worker owns
// the state so HTTP never blocks, and overflow drops are counted.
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
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// clientsByServerPresenceVersion frames the presence leaf. Version 1 listed every client and
// cost 1.4 TB a day, so its readers skip version 2 and use HTTP.
const clientsByServerPresenceVersion = 2

// presenceLeaf is the body of every per-server leaf.
var presenceLeaf = cxoutils.FrameGzip(clientsByServerPresenceVersion, nil)

// clientsByServerCXOBatchWindow spaces publishes, since each re-encodes the whole tree and
// 1s made discovery GC-bound. The visualizer tolerates 30s.
const clientsByServerCXOBatchWindow = 30 * time.Second

// clientsByServerKeepRoots keeps about five minutes of Roots, so a subscriber
// whose fill outlasts one publish can still fetch the objects it needs.
const clientsByServerKeepRoots = 10

// clientsByServerFlushWindow limits each server leaf to one re-gzip per window, to stop a
// flate CPU storm. Keep it well under the batch window.
const clientsByServerFlushWindow = 3 * time.Second

// clientsByServerReconcileEvery is how often expired clients leave the feed.
const clientsByServerReconcileEvery = 10 * time.Minute

// publishQueueDepth bounds queued publishes, with headroom for a restart herd. Overflow is
// dropped so HTTP never blocks.
const publishQueueDepth = 4096

// ClientsByServerCXOPublisher mirrors the clients-by-server view into a CXO feed. It starts
// when DMSG is on and is fed via SetClientsByServerCXOPublisher.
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

	// pendingDirty is the servers whose leaf needs re-encoding at the next flush. Only the
	// worker may touch it.
	pendingDirty map[cipher.PubKey]struct{}

	// present is the set of servers whose presence leaf is published. Worker-only.
	present map[cipher.PubKey]bool

	mu        sync.Mutex
	lastError error
}

// StartClientsByServerCXOPublisher builds an open-allowlist publisher, like the public HTTP
// routes. On error callers continue without it.
func StartClientsByServerCXOPublisher(dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*ClientsByServerCXOPublisher, error) {
	log := logging.MustGetLogger("dmsgd-cxo-clients-pub")

	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, treestore.PubConfig{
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

// run drains the queue with one worker, which keeps mutations in order. A slow treestore
// causes drops at submit, never a blocked HTTP goroutine.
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

// flushDirty re-encodes and Puts the leaves of pendingDirty servers. Only the worker may
// call it, on the flush ticker and at close.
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

// submit enqueues a publish without blocking, and counts drops on overflow.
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

// Close stops the worker and publisher, discarding pending events. Safe to call many times.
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

// PublishSetEntry updates each affected server's client set from old and new
// DelegatedServers. It ignores server entries and does not block.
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

	// Skip heartbeats with unchanged membership, since republishing every refresh pegged a CPU
	// core.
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

// PublishDelEntry removes a deleted client from its servers, with no tombstone leaf. The
// caller must read oldEntry before DelEntry. Non-blocking.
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

// flushServers Puts a server's presence leaf on its first client and Deletes it when none
// are left. Only the worker may call it.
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

// entryContentEqual compares entries for this view, ignoring Sequence, Timestamp and
// Signature, which change on every heartbeat.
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
