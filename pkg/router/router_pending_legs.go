// Package router pkg/router/router_pending_legs.go c2-net-routing
package router

import (
	"context"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// An aux leg arriving while the primary is still in rgsRaw is buffered and appended on
// registration, or the mux collapses (#80).
const (
	// pendingLegTTL must outlast handshakeAwaitTimeout so an early leg is still there when the
	// primary registers.
	pendingLegTTL = handshakeAwaitTimeout + 2*time.Second
	// maxPendingLegsPerDesc bounds memory for descriptors that never register.
	maxPendingLegsPerDesc = 32
	maxPendingLegsTotal   = 2048
)

type pendingLeg struct {
	rules    routing.EdgeRules
	deadline time.Time
}

// pendingLegs buffers aux mux legs whose route group is still initializing
// (present in rgsRaw, not yet rgsNs). It is safe for concurrent use.
type pendingLegs struct {
	mu     sync.Mutex
	byDesc map[routing.RouteDescriptor][]pendingLeg
	total  int
	// parked wakes runSweep, which sleeps while nothing is parked.
	parked chan struct{}
}

func newPendingLegs() *pendingLegs {
	return &pendingLegs{byDesc: make(map[routing.RouteDescriptor][]pendingLeg), parked: make(chan struct{}, 1)}
}

// park buffers a leg's rules until take or TTL. False means full, so the setup node is told
// it failed.
func (p *pendingLegs) park(desc routing.RouteDescriptor, rules routing.EdgeRules, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.total >= maxPendingLegsTotal || len(p.byDesc[desc]) >= maxPendingLegsPerDesc {
		return false
	}
	p.byDesc[desc] = append(p.byDesc[desc], pendingLeg{rules: rules, deadline: now.Add(pendingLegTTL)})
	p.total++
	select {
	case p.parked <- struct{}{}:
	default:
	}
	return true
}

// take removes and returns all legs parked for desc. Called when the route
// group for desc registers into rgsNs.
func (p *pendingLegs) take(desc routing.RouteDescriptor) []pendingLeg {
	p.mu.Lock()
	defer p.mu.Unlock()
	legs := p.byDesc[desc]
	if len(legs) == 0 {
		return nil
	}
	delete(p.byDesc, desc)
	p.total -= len(legs)
	return legs
}

// sweep drops legs past their deadline and returns the count dropped.
func (p *pendingLegs) sweep(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	dropped := 0
	for desc, legs := range p.byDesc {
		kept := legs[:0]
		for _, pl := range legs {
			if now.Before(pl.deadline) {
				kept = append(kept, pl)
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

// runSweep drops expired buffered legs until ctx is done, sleeping while empty.
func (p *pendingLegs) runSweep(ctx context.Context, log *logging.Logger) {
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
				log.WithField("dropped", n).Debug("Dropped buffered aux mux legs whose route group never registered")
			}
		}
	}
}

// empty reports whether nothing is parked.
func (p *pendingLegs) empty() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.total == 0
}
