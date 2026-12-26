// Package router pkg/router/router_pending.go c2-net-routing
package router

import (
	"context"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// Frames arriving between rule save and route group registration are parked and re-sent,
// since dropping the first noise handshake frame stalls the dial.
const (
	// pendingPacketTTL must exceed the registration window but stay well under
	// handshakeAwaitTimeout.
	pendingPacketTTL     = 2 * time.Second
	pendingSweepInterval = time.Second
	// Memory bounds: a flood of frames for descriptors that never register
	// must not grow the buffer without limit.
	maxPendingPerDesc = 16
	maxPendingTotal   = 1024
)

type pendingPacket struct {
	pkt      routing.Packet
	deadline time.Time
}

// pendingPackets buffers frames whose route group is not registered yet. Concurrency-safe.
type pendingPackets struct {
	mu     sync.Mutex
	byDesc map[routing.RouteDescriptor][]pendingPacket
	total  int
	// parked wakes runSweep, which sleeps while nothing is parked.
	parked chan struct{}
}

func newPendingPackets() *pendingPackets {
	return &pendingPackets{byDesc: make(map[routing.RouteDescriptor][]pendingPacket), parked: make(chan struct{}, 1)}
}

// park stores pkt for desc until take or TTL expiry. False means full, so drop the frame.
func (p *pendingPackets) park(desc routing.RouteDescriptor, pkt routing.Packet, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.total >= maxPendingTotal || len(p.byDesc[desc]) >= maxPendingPerDesc {
		return false
	}
	p.byDesc[desc] = append(p.byDesc[desc], pendingPacket{pkt: pkt, deadline: now.Add(pendingPacketTTL)})
	p.total++
	select {
	case p.parked <- struct{}{}:
	default:
	}
	return true
}

// take removes and returns all packets parked for desc. Called when the route
// group for desc registers.
func (p *pendingPackets) take(desc routing.RouteDescriptor) []pendingPacket {
	p.mu.Lock()
	defer p.mu.Unlock()
	pkts := p.byDesc[desc]
	if len(pkts) == 0 {
		return nil
	}
	delete(p.byDesc, desc)
	p.total -= len(pkts)
	return pkts
}

// sweep drops packets past their deadline and returns the count dropped.
func (p *pendingPackets) sweep(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	dropped := 0
	for desc, pkts := range p.byDesc {
		kept := pkts[:0]
		for _, pp := range pkts {
			if now.Before(pp.deadline) {
				kept = append(kept, pp)
			} else {
				dropped++
			}
		}
		if len(kept) == 0 {
			delete(p.byDesc, desc)
		} else {
			p.byDesc[desc] = kept
		}
	}
	p.total -= dropped
	return dropped
}

// runSweep drops expired parked packets until ctx is done, sleeping while empty.
func (p *pendingPackets) runSweep(ctx context.Context, log *logging.Logger) {
	for {
		if p.empty() {
			select {
			case <-ctx.Done():
				return
			case <-p.parked:
			}
		}
		select {
		case <-ctx.Done():
			return
		case now := <-time.After(pendingSweepInterval):
			if n := p.sweep(now); n > 0 && log != nil {
				log.WithField("dropped", n).Debug("Dropped parked packets whose route group never registered")
			}
		}
	}
}

// empty reports whether nothing is parked.
func (p *pendingPackets) empty() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.total == 0
}
