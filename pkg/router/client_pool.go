// Package router pkg/router/client_pool.go c2-net-routing
//
// ClientPool reuses RPC connections to visors to skip a DMSG noise handshake per setup
// request, keyed by PK and evicted after an idle TTL.
package router

import (
	"context"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// ClientPool is a thread-safe pool of reusable router RPC clients.
type ClientPool struct {
	mu        sync.Mutex
	clients   map[cipher.PubKey]*poolEntry
	dialer    network.Dialer
	ttl       time.Duration
	log       *logging.Logger
	done      chan struct{}
	closeOnce sync.Once
}

type poolEntry struct {
	client   *Client
	lastUsed time.Time
}

// maxPooledReuseIdle is the longest idle time before reuse. Past the stream read deadline
// the rpc.Client is shut down for good, so it sits 15s under that.
const maxPooledReuseIdle = streamIdleTimeoutForPool - 15*time.Second

// DefaultPoolTTL is how long an idle connection is pooled. It must not exceed
// maxPooledReuseIdle, or Get could hand out a dead connection.
const DefaultPoolTTL = maxPooledReuseIdle

// NewClientPool creates a pool that reuses connections to remote visors.
func NewClientPool(dialer network.Dialer, ttl time.Duration) *ClientPool {
	if ttl <= 0 {
		ttl = DefaultPoolTTL
	}
	p := &ClientPool{
		clients: make(map[cipher.PubKey]*poolEntry),
		dialer:  dialer,
		ttl:     ttl,
		log:     logging.MustGetLogger("client_pool"),
		done:    make(chan struct{}),
	}
	go p.evictLoop()
	return p
}

// Get returns a pooled or new client and removes it from the pool. The caller owns it and
// must Put it, or Close it if broken.
func (p *ClientPool) Get(ctx context.Context, pk cipher.PubKey) (*Client, error) {
	p.mu.Lock()
	entry, ok := p.clients[pk]
	if ok {
		delete(p.clients, pk)
	}
	p.mu.Unlock()

	if ok {
		// An rpc.Client cannot be probed cheaply, and past this idle time it is already shut down,
		// so discard it and dial fresh.
		if time.Since(entry.lastUsed) < maxPooledReuseIdle {
			return entry.client, nil
		}
		entry.client.Close() //nolint:errcheck,gosec
	}

	// Dial a new connection.
	return NewClient(ctx, p.dialer, pk)
}

// Put returns a client to the pool. An existing connection to the same PK is closed.
func (p *ClientPool) Put(client *Client) {
	if client == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	pk := client.rPK
	if old, ok := p.clients[pk]; ok {
		old.client.Close() //nolint:errcheck,gosec
	}
	p.clients[pk] = &poolEntry{
		client:   client,
		lastUsed: time.Now(),
	}
}

// Discard closes a client without returning it to the pool. Use this
// when the connection is known to be broken (RPC error, context cancel).
func (p *ClientPool) Discard(client *Client) {
	if client != nil {
		client.Close() //nolint:errcheck,gosec
	}
}

// Size returns the number of pooled connections.
func (p *ClientPool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.clients)
}

// Close closes all pooled connections and stops the eviction loop.
func (p *ClientPool) Close() {
	// Stop the eviction loop (idempotent — Close may be called more than once).
	p.closeOnce.Do(func() { close(p.done) })
	p.mu.Lock()
	defer p.mu.Unlock()
	for pk, entry := range p.clients {
		entry.client.Close() //nolint:errcheck,gosec
		delete(p.clients, pk)
	}
}

func (p *ClientPool) evictLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			p.evict()
		}
	}
}

func (p *ClientPool) evict() {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for pk, entry := range p.clients {
		if now.Sub(entry.lastUsed) > p.ttl {
			entry.client.Close() //nolint:errcheck,gosec
			delete(p.clients, pk)
		}
	}
}
