// Package api pkg/deployment/ar/api/cxo_publisher.go c3-net-discovery
//
// CXO publisher of AR bindings by peer PK (layout in arfeed), additive to GET /resolve.
// Store writes mark peers dirty without blocking, and a periodic resync drops expired ones.
package api

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/deployment/ar/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// bindingsBatchWindow is how long treestore coalesces mutations before publishing. Each
// publish re-encodes the whole tree, so it trades publish frequency against CPU.
const bindingsBatchWindow = 30 * time.Second

// arKeepRoots keeps about five minutes of Roots, so a visor whose fill
// outlasts one publish can still fetch the objects it needs.
const arKeepRoots = 10

// bindingsFlushWindow coalesces leaf re-encodes so one bucket is not gzipped repeatedly.
// Keep it well under bindingsBatchWindow so buckets are current when published.
const bindingsFlushWindow = 3 * time.Second

// bindingsResyncInterval is how often the tree is rebuilt from the store. It bounds how
// long an expired binding lingers, since expiry calls no DelBind.
const bindingsResyncInterval = 5 * time.Minute

// bindingsQueueDepth bounds pending dirty marks, with room for a restart surge.
// Overflow is dropped and counted, so store writes never block.
const bindingsQueueDepth = 8192

// bindableTypes is the set of transport types the AR stores bindings for, and
// therefore the set the feed carries.
var bindableTypes = []types.Type{types.STCPR, types.SUDPH, types.QUIC, types.WT}

// dirtyMark is one (peer, transport type) pair awaiting a re-resolve.
type dirtyMark struct {
	pk cipher.PubKey
	t  types.Type
}

// BindingsCXOPublisher mirrors the address-resolver's bindings onto a CXO
// TreeStore feed keyed by peer public key.
type BindingsCXOPublisher struct {
	pub   *treestore.Publisher
	store store.Store
	log   *logging.Logger

	// flushWindow and resyncInterval are fields rather than constants so a
	// test can drive the worker at a pace it can wait on.
	flushWindow    time.Duration
	resyncInterval time.Duration

	marks chan dirtyMark
	done  chan struct{}
	wg    sync.WaitGroup

	dropped atomic.Uint64 // atomic; bumped when marks overflows

	// state and pending are owned only by the run goroutine, so they need no lock.
	state   map[cipher.PubKey]*arfeed.PeerBindings
	pending map[dirtyMark]struct{}

	mu        sync.Mutex
	lastError error
}

// StartBindingsCXOPublisher starts the publisher with an immediate resync and an open
// allowlist, like GET /resolve. On error callers continue with HTTP alone.
func StartBindingsCXOPublisher(dmsgC *dmsg.Client, sk cipher.SecKey, st store.Store, logger logging.FieldLogger) (*BindingsCXOPublisher, error) {
	log := logging.MustGetLogger("ar-cxo-bindings-pub")

	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, treestore.PubConfig{
		Logger:      log,
		InMemoryDB:  true, // the tree is recomputed from the store on every resync
		DmsgPort:    skyenv.DmsgARBindingsCXOPort,
		BatchWindow: bindingsBatchWindow,
		KeepRoots:   arKeepRoots,
	})
	if err != nil {
		return nil, err
	}
	pub.SetAllowlist(nil)

	p := newBindingsCXOPublisher(pub, st, log, bindingsFlushWindow, bindingsResyncInterval)

	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgARBindingsCXOPort).
			Info("CXO bindings publisher running")
	}
	return p, nil
}

// newBindingsCXOPublisher wires the worker to an existing treestore publisher, so tests
// can run it over native TCP without dmsg.
func newBindingsCXOPublisher(pub *treestore.Publisher, st store.Store, log *logging.Logger,
	flushWindow, resyncInterval time.Duration) *BindingsCXOPublisher {
	p := &BindingsCXOPublisher{
		pub:            pub,
		store:          st,
		log:            log,
		flushWindow:    flushWindow,
		resyncInterval: resyncInterval,
		marks:          make(chan dirtyMark, bindingsQueueDepth),
		done:           make(chan struct{}),
		state:          make(map[cipher.PubKey]*arfeed.PeerBindings),
		pending:        make(map[dirtyMark]struct{}),
	}
	p.wg.Add(1)
	go p.run()
	return p
}

// FeedPK returns the publisher's feed PK (the AR's own PK).
func (p *BindingsCXOPublisher) FeedPK() cipher.PubKey { return p.pub.Feed() }

// Dropped returns the cumulative count of dropped dirty marks.
func (p *BindingsCXOPublisher) Dropped() uint64 {
	if p == nil {
		return 0
	}
	return p.dropped.Load()
}

// LastError returns the most recent publish error, or nil.
func (p *BindingsCXOPublisher) LastError() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastError
}

// Close stops the worker and the underlying publisher. Safe to call twice.
func (p *BindingsCXOPublisher) Close() error {
	if p == nil || p.pub == nil {
		return nil
	}
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	p.wg.Wait()
	return p.pub.Close()
}

// MarkDirty records that a peer's binding must be re-read from the store. It does not
// block and is safe from any goroutine, as it runs on the write paths.
func (p *BindingsCXOPublisher) MarkDirty(t types.Type, pk cipher.PubKey) {
	if p == nil || pk == (cipher.PubKey{}) {
		return
	}
	select {
	case p.marks <- dirtyMark{pk: pk, t: types.NormalizeType(t)}:
	case <-p.done:
	default:
		dropped := p.dropped.Add(1)
		if dropped&(dropped-1) == 0 {
			p.log.WithField("dropped_total", dropped).
				Warn("CXO bindings mark queue full; dropping (peer recovers on the next resync)")
		}
	}
}

// run is the single worker. It owns state and pending.
func (p *BindingsCXOPublisher) run() {
	defer p.wg.Done()

	// Materialize all 256 buckets so every level is dense from the first Root and readers can
	// address a bucket by index.
	paths := make(map[string]struct{}, arfeed.BucketCount)
	for i := range arfeed.BucketCount {
		paths[arfeed.BucketPathAt(i)] = struct{}{}
	}
	p.encodeBuckets(paths)
	p.resync()

	flush := time.NewTicker(p.flushWindow)
	defer flush.Stop()
	resync := time.NewTicker(p.resyncInterval)
	defer resync.Stop()

	for {
		select {
		case <-p.done:
			return
		case m := <-p.marks:
			p.pending[m] = struct{}{}
		case <-flush.C:
			p.flush()
		case <-resync.C:
			p.resync()
		}
	}
}

// definitelyAbsent reports whether err means there really is no binding. A store failure
// must not count, or the feed would publish false absences.
func definitelyAbsent(err error) bool {
	return errors.Is(err, store.ErrNoEntry) || errors.Is(err, store.ErrUnknownTransportType)
}

// flush re-reads pending marks and re-encodes affected buckets. Marks the store could not
// answer are kept for the next flush. Worker-only.
func (p *BindingsCXOPublisher) flush() {
	if len(p.pending) == 0 {
		return
	}
	pending := p.pending
	p.pending = make(map[dirtyMark]struct{})

	ctx, cancel := context.WithTimeout(context.Background(), p.flushWindow)
	defer cancel()

	dirty := make(map[string]struct{}, len(pending))
	for m := range pending {
		data, err := p.store.Resolve(ctx, m.t, m.pk)
		if err != nil && !definitelyAbsent(err) {
			// Transient: re-queue and leave whatever we already publish for
			// this peer in place.
			p.pending[m] = struct{}{}
			p.recordError(err)
			continue
		}
		rec := p.state[m.pk]
		if rec == nil {
			rec = &arfeed.PeerBindings{}
		}
		if err != nil {
			rec.Set(m.t, nil)
		} else {
			rec.Set(m.t, feedRecord(m.t, data))
		}
		if rec.Empty() {
			delete(p.state, m.pk)
		} else {
			p.state[m.pk] = rec
		}
		dirty[arfeed.BucketPath(m.pk)] = struct{}{}
	}
	p.encodeBuckets(dirty)
}

// resync rebuilds state from the store indexes and re-encodes changed buckets. Only this
// removes peers whose binding expired by TTL. Worker-only.
func (p *BindingsCXOPublisher) resync() {
	ctx, cancel := context.WithTimeout(context.Background(), p.resyncInterval/2)
	defer cancel()

	next := make(map[cipher.PubKey]*arfeed.PeerBindings, len(p.state))
	for _, t := range bindableTypes {
		pks, err := p.store.GetAll(ctx, t)
		if err != nil {
			p.log.WithError(err).WithField("type", t).
				Debug("CXO bindings resync: index read failed; keeping previous state for this type")
			p.recordError(err)
			// A partial resync would publish an absence that is not real, so
			// abandon this round entirely and retry on the next tick.
			return
		}
		for _, raw := range pks {
			var pk cipher.PubKey
			if err := pk.UnmarshalText([]byte(raw)); err != nil {
				continue
			}
			data, err := p.store.Resolve(ctx, t, pk)
			if err != nil {
				if definitelyAbsent(err) {
					continue // TTL'd out between the index read and now
				}
				// The store could not answer, so keep the published value to avoid a false absence.
				p.recordError(err)
				if prev := p.state[pk].Get(t); prev != nil {
					rec := next[pk]
					if rec == nil {
						rec = &arfeed.PeerBindings{}
						next[pk] = rec
					}
					rec.Set(t, prev)
				}
				continue
			}
			rec := next[pk]
			if rec == nil {
				rec = &arfeed.PeerBindings{}
				next[pk] = rec
			}
			rec.Set(t, feedRecord(t, data))
		}
	}

	// Re-encode every bucket that gained, lost or changed a peer. An unchanged bucket is a
	// wire no-op in CXO, so a coarse dirty set only costs local gzip.
	dirty := make(map[string]struct{})
	for pk := range p.state {
		if _, still := next[pk]; !still {
			dirty[arfeed.BucketPath(pk)] = struct{}{}
		}
	}
	for pk := range next {
		dirty[arfeed.BucketPath(pk)] = struct{}{}
	}
	p.state = next
	p.encodeBuckets(dirty)
	p.clearError()
}

// feedRecord is the copy of a binding the feed carries. A sudph record loses its
// port: no feed reader dials sudph, and the NAT port moving was most bucket churn.
func feedRecord(t types.Type, data addrresolver.VisorData) *addrresolver.VisorData {
	if types.NormalizeType(t) == types.SUDPH {
		if host, _, err := net.SplitHostPort(data.RemoteAddr); err == nil {
			data.RemoteAddr = host
		}
		data.Port = ""
	}
	return &data
}

// encodeBuckets re-encodes and Puts each named bucket from the current state.
// Worker-only.
func (p *BindingsCXOPublisher) encodeBuckets(paths map[string]struct{}) {
	if len(paths) == 0 {
		return
	}
	byBucket := make(map[string]map[cipher.PubKey]*arfeed.PeerBindings, len(paths))
	for pk, rec := range p.state {
		path := arfeed.BucketPath(pk)
		if _, want := paths[path]; !want {
			continue
		}
		m := byBucket[path]
		if m == nil {
			m = make(map[cipher.PubKey]*arfeed.PeerBindings)
			byBucket[path] = m
		}
		m[pk] = rec
	}
	// Use one PutBatch, since each separate write can trigger a whole-tree re-encode. It
	// matters most at startup, which writes every bucket.
	ops := make([]treestore.PutOp, 0, len(paths))
	for path := range paths {
		blob, err := arfeed.EncodeBucket(byBucket[path])
		if err != nil {
			p.log.WithError(err).WithField("bucket", path).Debug("CXO bindings: bucket encode failed")
			p.recordError(err)
			continue
		}
		// An empty bucket is still published (as an empty map) rather than
		// deleted: every level must stay dense for index addressing to work.
		ops = append(ops, treestore.PutOp{Path: path, Value: blob})
	}
	if err := p.pub.PutBatch(ops); err != nil {
		p.log.WithError(err).Debug("CXO bindings: bucket PutBatch failed")
		p.recordError(err)
	}
}

func (p *BindingsCXOPublisher) recordError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastError = err
}

func (p *BindingsCXOPublisher) clearError() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastError = nil
}

// Publisher returns the underlying feed publisher, for introspection.
func (x *BindingsCXOPublisher) Publisher() *treestore.Publisher { return x.pub }
