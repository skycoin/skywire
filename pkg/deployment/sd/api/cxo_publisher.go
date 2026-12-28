// Package api pkg/deployment/sd/api/cxo_publisher.go c3-net-discovery
//
// CXO publisher of the services tree: one gzipped, PK-sorted JSON leaf per service type,
// services/<type>/all. Absence means deregistered. Puts never block HTTP and may be dropped.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// servicesBatchVersion is the wire version byte of the batched per-type leaf. Bump it on any
// breaking encoding change, as readers reject other values and fall back.
const servicesBatchVersion = 1

// publishQueueDepth bounds in-flight publishes, with headroom for a restart herd. Overflow is
// dropped and the HTTP path never blocks.
const publishQueueDepth = 4096

// ServicesCXOPublisher mirrors SD's services into a CXO TreeStore feed. It starts with SD
// whenever DMSG is enabled, and the API calls it via SetServicesCXOPublisher.
type ServicesCXOPublisher struct {
	pub *treestore.Publisher
	log *logging.Logger

	events chan func()
	done   chan struct{}
	wg     sync.WaitGroup

	dropped atomic.Uint64 // atomic; incremented on queue overflow

	// state maps service type to PK to the service's JSON. Only the worker goroutine (run) owns
	// it, so it needs no lock.
	state map[string]map[cipher.PubKey][]byte
	// putAt is when each entry was last registered. Worker-only, like state.
	putAt map[string]map[cipher.PubKey]time.Time

	mu        sync.Mutex
	lastError error
}

// servicesKeepRoots keeps about a minute of Roots at the default 1 s batch, so a
// visor whose fill outlasts several publishes can still fetch the objects it needs.
const servicesKeepRoots = 60

// StartServicesCXOPublisher builds a publisher with an open allowlist, as the HTTP reads are
// public. On error, callers log and continue on HTTP, which remains the source of truth.
func StartServicesCXOPublisher(_ context.Context, dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*ServicesCXOPublisher, error) {
	log := logging.MustGetLogger("sd-cxo-services-pub")

	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, treestore.PubConfig{
		Logger:     log,
		InMemoryDB: true, // services are always recomputed from redis on next mutation/sweep
		DmsgPort:   skyenv.DmsgSDServicesCXOPort,
		KeepRoots:  servicesKeepRoots,
	})
	if err != nil {
		return nil, err
	}
	pub.SetAllowlist(nil)

	p := &ServicesCXOPublisher{
		pub:    pub,
		log:    log,
		events: make(chan func(), publishQueueDepth),
		done:   make(chan struct{}),
		state:  make(map[string]map[cipher.PubKey][]byte),
		putAt:  make(map[string]map[cipher.PubKey]time.Time),
	}
	p.wg.Add(1)
	go p.run()

	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgSDServicesCXOPort).
			Info("CXO services publisher running")
	}
	return p, nil
}

// run drains the publish queue with a single worker, which keeps Puts and Deletes of one
// path in order. A slow treestore causes drops but never blocks HTTP.
func (p *ServicesCXOPublisher) run() {
	defer p.wg.Done()
	for {
		select {
		case <-p.done:
			return
		case fn := <-p.events:
			fn()
		}
	}
}

// submit queues a publish operation without blocking. On overflow it drops and counts it.
func (p *ServicesCXOPublisher) submit(fn func()) {
	select {
	case p.events <- fn:
	default:
		dropped := p.dropped.Add(1)
		// Log the first drop and each power of two, so a backlog is visible without spam.
		if dropped&(dropped-1) == 0 {
			p.log.WithField("dropped_total", dropped).
				Warn("CXO publish queue full; dropping mirror event")
		}
	}
}

// FeedPK returns the feed PK, which is SD's own. Subscribers connect to it on
// skyenv.DmsgSDServicesCXOPort.
func (p *ServicesCXOPublisher) FeedPK() cipher.PubKey { return p.pub.Feed() }

// Dropped returns how many publishes were dropped on a full queue. A rising count means slow
// subscribers are degrading the mirror.
func (p *ServicesCXOPublisher) Dropped() uint64 {
	if p == nil {
		return 0
	}
	return p.dropped.Load()
}

// Close stops the worker and publisher, discarding pending events. It is safe to call more
// than once.
func (p *ServicesCXOPublisher) Close() error {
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

// PutEntry mirrors a register or update, re-encoding the type's leaf only if the content
// changed. It does not block and drops on a full queue.
func (p *ServicesCXOPublisher) PutEntry(svc *servicedisc.Service) {
	if p == nil || p.pub == nil || svc == nil {
		return
	}
	if svc.Type == "" {
		return
	}
	// Marshal in the caller, so the worker does not encode behind the publisher mutex and a bad
	// entry is rejected synchronously.
	body, err := json.Marshal(svc.Public())
	if err != nil {
		p.log.WithError(err).Debug("Failed to marshal service entry leaf")
		p.recordError(err)
		return
	}
	svcType := svc.Type
	pk, now := svc.Addr.PubKey(), time.Now()
	p.submit(func() {
		if p.putAt[svcType] == nil {
			p.putAt[svcType] = make(map[cipher.PubKey]time.Time)
		}
		p.putAt[svcType][pk] = now
		// A byte-identical re-register changes nothing for subscribers, so skip the re-encode.
		if cur := p.state[svcType]; cur != nil && bytes.Equal(cur[pk], body) {
			return
		}
		p.stateSet(svcType, pk, body)
		p.flushType(svcType)
	})
}

// ReplaceType makes services, read from the store at readAt, the whole set of a type, so
// that expired ones leave the feed. Entries registered since readAt stay.
func (p *ServicesCXOPublisher) ReplaceType(svcType string, services []servicedisc.Service, readAt time.Time) {
	if p == nil || p.pub == nil {
		return
	}
	bodies := make(map[cipher.PubKey][]byte, len(services))
	for i := range services {
		body, err := json.Marshal(services[i].Public())
		if err != nil {
			p.recordError(err)
			return
		}
		bodies[services[i].Addr.PubKey()] = body
	}
	p.submit(func() {
		for pk, at := range p.putAt[svcType] {
			if at.Before(readAt) {
				delete(p.putAt[svcType], pk)
			} else if body := p.state[svcType][pk]; body != nil {
				bodies[pk] = body
			}
		}
		if maps.EqualFunc(p.state[svcType], bodies, bytes.Equal) {
			return
		}
		p.state[svcType] = bodies
		p.flushType(svcType)
	})
}

// DelEntry mirrors a deregister or expiry. The service's absence from the type's leaf is the
// deletion signal. It does not block.
func (p *ServicesCXOPublisher) DelEntry(svcType string, pk cipher.PubKey) {
	if p == nil || p.pub == nil || svcType == "" {
		return
	}
	p.submit(func() {
		if cur := p.state[svcType]; cur == nil || cur[pk] == nil {
			return // already absent — nothing to re-encode
		}
		p.stateDel(svcType, pk)
		p.flushType(svcType)
	})
}

// stateSet records a service's JSON body under its type. Worker-only.
func (p *ServicesCXOPublisher) stateSet(svcType string, pk cipher.PubKey, body []byte) {
	svcs := p.state[svcType]
	if svcs == nil {
		svcs = make(map[cipher.PubKey][]byte)
		p.state[svcType] = svcs
	}
	svcs[pk] = body
}

// stateDel removes a service from its type's set. Worker-only.
func (p *ServicesCXOPublisher) stateDel(svcType string, pk cipher.PubKey) {
	if svcs := p.state[svcType]; svcs != nil {
		delete(svcs, pk)
	}
}

// flushType re-encodes and Puts a type's leaf, or deletes it and the type when no services
// are left. Only the worker may call it.
func (p *ServicesCXOPublisher) flushType(svcType string) {
	svcs := p.state[svcType]
	path := batchLeafPath(svcType)
	if len(svcs) == 0 {
		delete(p.state, svcType)
		if err := p.pub.Delete(path); err != nil {
			p.log.WithError(err).WithField("path", path).Debug("Failed to delete emptied services leaf")
		}
		return
	}
	blob := encodeServicesBatch(svcs)
	if err := p.pub.Put(path, blob); err != nil {
		p.log.WithError(err).WithField("path", path).Debug("Failed to publish services batch leaf")
		p.recordError(err)
	}
}

// encodeServicesBatch builds a type's leaf as a framed, gzipped JSON array sorted by PK, so
// an unchanged set gives identical bytes.
func encodeServicesBatch(svcs map[cipher.PubKey][]byte) []byte {
	pks := make([]cipher.PubKey, 0, len(svcs))
	for pk := range svcs {
		pks = append(pks, pk)
	}
	slices.SortFunc(pks, func(a, b cipher.PubKey) int {
		return bytes.Compare(a[:], b[:])
	})
	payload := make([]byte, 0, 2+len(pks)*256)
	payload = append(payload, '[')
	for i, pk := range pks {
		if i > 0 {
			payload = append(payload, ',')
		}
		payload = append(payload, svcs[pk]...)
	}
	payload = append(payload, ']')
	return cxoutils.FrameGzip(servicesBatchVersion, payload)
}

func (p *ServicesCXOPublisher) recordError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastError = err
}

// LastError returns the most recent publish error, or nil. Exposed
// for /health-style introspection.
func (p *ServicesCXOPublisher) LastError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastError
}

// BatchLeafPath is exported so subscribers can construct the batched
// per-type leaf path without duplicating the format string.
func BatchLeafPath(svcType string) string { return batchLeafPath(svcType) }

func batchLeafPath(svcType string) string {
	return fmt.Sprintf("services/%s/all", svcType)
}

// Publisher returns the underlying feed publisher, for introspection.
func (x *ServicesCXOPublisher) Publisher() *treestore.Publisher { return x.pub }
