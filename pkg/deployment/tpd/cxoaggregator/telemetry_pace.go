// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/telemetry_pace.go c3-net-discovery
//
// Telemetry applies once per window per (transport, edge). Held snapshots are flushed later,
// dated by arrival, and identical rows reapply after unchangedRefresh.
package cxoaggregator

import (
	"context"
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// telemetryApplyEvery is the default minimum gap between applies of a (transport, reporter)
// snapshot, long to save redis load. Today's figures lag up to one window.
const telemetryApplyEvery = 15 * time.Minute

// maxTelemetryApplyEvery bounds the window so the store's 1 h latency and
// throughput records get at least two writes per TTL.
const maxTelemetryApplyEvery = 30 * time.Minute

// unchangedRefresh is how long a row identical to the last one applied may
// go unwritten. Under the store's 1 h latency TTL and 7 day bw:prev TTL.
const unchangedRefresh = 45 * time.Minute

// telemetryFlushEvery is how often held snapshots are checked for flushing.
const telemetryFlushEvery = 30 * time.Second

// telKey identifies one edge's report of one transport.
type telKey struct {
	id       uuid.UUID
	reporter cipher.PubKey
}

// tpCode is a transport type as an index into a shared table, so a held
// snapshot carries one byte instead of a string header. Code 0 is "".
type tpCode uint8

var tpCodes = struct {
	sync.RWMutex
	names []string
	idx   map[string]tpCode
}{names: []string{""}, idx: map[string]tpCode{"": 0}}

// tpCodeOf returns the code for s. Once 255 types are known, a new one is
// held as "", so junk types from the network cannot grow the table.
func tpCodeOf(s string) tpCode {
	tpCodes.RLock()
	c, ok := tpCodes.idx[s]
	tpCodes.RUnlock()
	if ok {
		return c
	}
	tpCodes.Lock()
	defer tpCodes.Unlock()
	if c, ok := tpCodes.idx[s]; ok {
		return c
	}
	if len(tpCodes.names) > math.MaxUint8 {
		return 0
	}
	s = strings.Clone(s)
	c = tpCode(len(tpCodes.names)) //nolint:gosec // bounded above
	tpCodes.names = append(tpCodes.names, s)
	tpCodes.idx[s] = c
	return c
}

func (c tpCode) String() string {
	tpCodes.RLock()
	defer tpCodes.RUnlock()
	return tpCodes.names[c]
}

// telSnap is one telemetry report.
type telSnap struct {
	sent, recv             uint64
	throughput             float64
	latMin, latMax, latAvg float64
	// at is when the report arrived, in Unix nanoseconds; the store dates
	// the row by it. Zero means unset.
	at int64
	tp tpCode
	// sameNet: the reporter marked the peer as on its own network
	// (telemetrywire.TypeFlagSameNetwork).
	sameNet bool
}

func (s telSnap) tpType() string { return s.tp.String() }

func (s telSnap) atTime() time.Time {
	if s.at == 0 {
		return time.Time{}
	}
	return time.Unix(0, s.at)
}

func (s telSnap) hasLatency() bool { return s.latMin > 0 && s.latMax > 0 && s.latAvg > 0 }

// merge folds an older held snapshot into a newer one: counters and latency
// are the newer's (latency only if it has one), throughput the peak.
func (s telSnap) merge(older telSnap) telSnap {
	if older.throughput > s.throughput {
		s.throughput = older.throughput
	}
	if !s.hasLatency() && older.hasLatency() {
		s.latMin, s.latMax, s.latAvg = older.latMin, older.latMax, older.latAvg
	}
	// Once marked same-network within the window, the window is.
	s.sameNet = s.sameNet || older.sameNet
	return s
}

// sum fingerprints everything a row writes except throughput, which the
// store keeps as a peak and is compared on its own.
func (s telSnap) sum() uint64 {
	var buf [42]byte
	for i, v := range [5]uint64{s.sent, s.recv, math.Float64bits(s.latMin), math.Float64bits(s.latMax), math.Float64bits(s.latAvg)} {
		binary.LittleEndian.PutUint64(buf[i*8:], v)
	}
	if s.sameNet {
		buf[40] = 1
	}
	buf[41] = byte(s.tp)
	return xxhash.Sum64(buf[:])
}

// pacedTel times are Unix nanoseconds, zero meaning never.
type pacedTel struct {
	applied int64
	day     int64
	pending *telSnap
	// wrote, lastSum and lastTput describe the last row written.
	wrote    int64
	lastSum  uint64
	lastTput float64
}

// telemetryPacer holds back snapshots that arrive inside their window. Its
// zero value is ready to use.
type telemetryPacer struct {
	mu sync.Mutex
	m  map[telKey]*pacedTel
	// every is the apply window in nanoseconds; zero means the default.
	every atomic.Int64
}

// window returns the apply window in force.
func (p *telemetryPacer) window() time.Duration {
	if d := time.Duration(p.every.Load()); d > 0 {
		return d
	}
	return telemetryApplyEvery
}

// setWindow changes the apply window, taking effect with the next report.
// Zero or less restores the default; it is capped at maxTelemetryApplyEvery.
func (p *telemetryPacer) setWindow(d time.Duration) {
	p.every.Store(int64(min(d, maxTelemetryApplyEvery)))
}

func utcDay(ns int64) int64 { return ns / int64(24*time.Hour) }

// take records that s is due at now and reports whether it must be written:
// false when it repeats the last row written and that is recent enough.
func (e *pacedTel) take(s telSnap, now time.Time) bool {
	day, nowNs := utcDay(s.at), now.UnixNano()
	sum := s.sum()
	same := e.wrote != 0 && e.day == day && sum == e.lastSum &&
		s.throughput <= e.lastTput && nowNs-e.wrote < int64(unchangedRefresh)
	e.applied, e.day, e.pending = nowNs, day, nil
	if same {
		return false
	}
	e.wrote, e.lastSum, e.lastTput = nowNs, sum, s.throughput
	return true
}

// offer returns the snapshots to apply now, oldest first: none when s is
// held back, and the held one of a previous UTC day ahead of s.
func (p *telemetryPacer) offer(k telKey, s telSnap, now time.Time) []telSnap {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = make(map[telKey]*pacedTel)
	}
	if s.at == 0 {
		s.at = now.UnixNano()
	}
	day := utcDay(s.at)
	e := p.m[k]
	if e == nil {
		e = &pacedTel{}
		p.m[k] = e
	}
	var out []telSnap
	if e.pending != nil {
		if utcDay(e.pending.at) != day {
			if old := *e.pending; e.take(old, now) {
				out = append(out, old)
			}
		} else {
			s = s.merge(*e.pending)
		}
	}
	if e.day == day && now.UnixNano()-e.applied < int64(p.window()) {
		e.pending = &s
		return out
	}
	if e.take(s, now) {
		out = append(out, s)
	}
	return out
}

// retry puts back snapshots whose write failed, so the next flush writes them
// again and an identical report is not taken for one already written.
func (p *telemetryPacer) retry(failed []heldSnap) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = make(map[telKey]*pacedTel)
	}
	for _, h := range failed {
		e := p.m[h.k]
		if e == nil {
			e = &pacedTel{}
			p.m[h.k] = e
		}
		e.wrote, e.applied = 0, 0
		switch s := h.s; {
		case e.pending == nil:
			e.pending = &s
		case utcDay(e.pending.at) == utcDay(s.at):
			m := e.pending.merge(s)
			e.pending = &m
		}
	}
}

type heldSnap struct {
	k telKey
	s telSnap
}

// due takes the held snapshots whose window has passed or UTC day has ended, and forgets
// entries idle long enough that their transport is gone.
func (p *telemetryPacer) due(now time.Time) []heldSnap {
	p.mu.Lock()
	defer p.mu.Unlock()
	window, nowNs := int64(p.window()), now.UnixNano()
	var out []heldSnap
	for k, e := range p.m {
		if e.pending != nil {
			if nowNs-e.applied >= window || utcDay(nowNs) != utcDay(e.pending.at) {
				if s := *e.pending; e.take(s, now) {
					out = append(out, heldSnap{k, s})
				}
			}
			continue
		}
		if nowNs-e.applied > int64(telemetryStateSweepAfter) {
			delete(p.m, k)
		}
	}
	return out
}

// SetTelemetryApplyEvery changes how often one edge's report of one
// transport is applied, live. Zero or less restores the 15 min default.
func (a *Aggregator) SetTelemetryApplyEvery(d time.Duration) { a.pace.setWindow(d) }

// TelemetryApplyEvery returns the apply window in force.
func (a *Aggregator) TelemetryApplyEvery() time.Duration { return a.pace.window() }

// drain takes every held snapshot, due or not.
func (p *telemetryPacer) drain() []heldSnap {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []heldSnap
	for k, e := range p.m {
		if e.pending != nil {
			out = append(out, heldSnap{k, *e.pending})
			e.pending = nil
		}
	}
	return out
}

// telemetryDrainTimeout bounds writing the held snapshots at shutdown.
const telemetryDrainTimeout = 10 * time.Second

// flushPaced applies held snapshots as their windows pass, until ctx ends, and then the
// rest.
func (a *Aggregator) flushPaced(ctx context.Context) {
	t := time.NewTicker(telemetryFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), telemetryDrainTimeout)
			defer cancel()
			a.applyDue(last, a.pace.drain())
			return
		case <-t.C:
			a.applyDue(ctx, a.pace.due(time.Now()))
		}
	}
}
