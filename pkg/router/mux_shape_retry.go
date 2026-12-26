// Package router pkg/router/mux_shape_retry.go c2-net-routing
//
// Retry backoff per transport for unacked re-homes and splits, since retrying every tick
// kept a leg quiesced. Prefers the direct leg.
package router

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// shapeRetryCeilingFactor caps the doubling as a multiple of shape.retry_backoff.
const shapeRetryCeilingFactor = 20

// shapeRetryTTL drops the record of a transport nothing has asked about for
// well past its longest possible backoff.
const shapeRetryTTL = time.Hour

// shapeRetryEntry is one chain's move history: how long it is being left
// alone, and how many unacknowledged moves it has behind it.
type shapeRetryEntry struct {
	until time.Time
	step  time.Duration
	fails uint64
}

// shapeRetryLedger remembers unanswered moves by transport, since pruning renumbers leg
// indices.
type shapeRetryLedger struct {
	mu      sync.Mutex
	entries map[uuid.UUID]*shapeRetryEntry
}

var shapeRetries = &shapeRetryLedger{entries: map[uuid.UUID]*shapeRetryEntry{}}

// backedOff reports whether tp is inside its backoff and must not be asked
// again yet.
func (l *shapeRetryLedger) backedOff(tp uuid.UUID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[tp]
	return e != nil && now.Before(e.until)
}

// fails is how many unacknowledged moves tp has behind it — the converger's
// "recent ack history", used to rank one candidate leg against another.
func (l *shapeRetryLedger) fails(tp uuid.UUID) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[tp]; e != nil {
		return e.fails
	}
	return 0
}

// fail records an unacked move, doubles the backoff and returns when to retry. It is reached
// only after expiry, so log once.
func (l *shapeRetryLedger) fail(tp uuid.UUID, now time.Time, base time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[tp]
	if e == nil {
		e = &shapeRetryEntry{}
		l.entries[tp] = e
	}
	switch {
	case e.step <= 0:
		e.step = base
	case e.step < base*shapeRetryCeilingFactor:
		e.step *= 2
	}
	if max := base * shapeRetryCeilingFactor; e.step > max {
		e.step = max
	}
	e.fails++
	e.until = now.Add(e.step)
	for k, v := range l.entries {
		if k != tp && now.Sub(v.until) > shapeRetryTTL {
			delete(l.entries, k)
		}
	}
	return e.step
}

// ok clears a chain's history after a move it DID acknowledge.
func (l *shapeRetryLedger) ok(tp uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, tp)
}

// shapeLeg is one candidate for a decompose: which leg, on which transport,
// and whether that transport reaches the exit itself.
type shapeLeg struct {
	idx    int
	tp     uuid.UUID
	direct bool
}

// shapeLegs lists the legs of this group a decompose may give back: every live
// leg ABOVE the first, since the first leg IS the tunnel (I6).
func (rg *RouteGroup) shapeLegs() []shapeLeg {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	dst := rg.farEndPK()
	out := make([]shapeLeg, 0, len(rg.legs))
	for i, lg := range rg.legs {
		tp := lg.tp
		if i == 0 || tp == nil || tp.Closed() {
			continue
		}
		out = append(out, shapeLeg{idx: i, tp: tp.Entry.ID, direct: tp.Remote() == dst})
	}
	return out
}

// firstLegTpID names the chain a pooled standby group IS — the transport a
// re-home of it would move. Zero when the group holds no live leg.
func (rg *RouteGroup) firstLegTpID() uuid.UUID {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && !tp.Closed() {
			return tp.Entry.ID
		}
	}
	return uuid.UUID{}
}

// splitCandidate picks a leg outside its backoff, direct first, then fewest failures, then
// highest index.
func splitCandidate(g *RouteGroup, now time.Time) (shapeLeg, int, bool) {
	legs := g.shapeLegs()
	var best shapeLeg
	found, held := false, 0
	for _, l := range legs {
		if shapeRetries.backedOff(l.tp, now) {
			held++
			continue
		}
		if !found || betterSplitCandidate(l, best) {
			best, found = l, true
		}
	}
	return best, held, found
}

// betterSplitCandidate orders direct before transited, then fewer failures, then higher leg
// index.
func betterSplitCandidate(a, b shapeLeg) bool {
	if a.direct != b.direct {
		return a.direct
	}
	af, bf := shapeRetries.fails(a.tp), shapeRetries.fails(b.tp)
	if af != bf {
		return af < bf
	}
	return a.idx > b.idx
}

// shapeLegHint describes a leg in a log line without truncating anything.
func shapeLegHint(l shapeLeg) string {
	if l.direct {
		return "direct"
	}
	return "transited"
}
