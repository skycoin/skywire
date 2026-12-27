// Package skysocks pkg/skysocks/tunnel_promoter.go c4-app-proxy
//
// tunnel_promoter.go holds the promoter, which swaps a standby in for a worse active
// tunnel and auditions idle standbys to measure their capacity.
package skysocks

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/router"
)

// The promoter's cadence and dampers. A swap needs a big (margin), lasting (hold)
// advantage that is not soon undone (park hold, legParkMinHold, see #4968).
const (
	tunnelPromoteInterval = 5 * time.Second
	tunnelPromoteMargin   = 1.25
	tunnelPromoteHold     = 15 * time.Second
	tunnelParkMinHold     = 30 * time.Second
)

// Defaults of the capacity knobs. The goodput margin is bigger than the RTT one, since
// replacing a working tunnel needs a higher bar.
const (
	tunnelGoodputAlpha         = 0.25
	tunnelGoodputFresh         = 2 * time.Minute
	tunnelGoodputMinWindows    = 2
	tunnelPromoteGoodputMargin = 1.5
	tunnelPromoteQuietBytes    = int64(256 << 10)
	tunnelPromoteIdleBps       = int64(64 << 10)
)

// The audition hands an unmeasured standby a sibling chunk stream while all tunnels are
// idle. Keepalives cannot measure capacity (#4965), and it costs no extra bytes.
const (
	tunnelAuditionWindow   = 30 * time.Second
	tunnelAuditionEvery    = 60 * time.Second
	tunnelAuditionParallel = 3
)

// tunnelRTTMinWindow matches tunnelParkMinHold so a tunnel must look worse for a whole
// park. tunnelRTTSamplesCap bounds samples per tunnel and is slack at a 5 s ping.
const (
	tunnelRTTMinWindow  = 30 * time.Second
	tunnelRTTSamplesCap = 64
)

// tunnelRTTSample is one raw yamux-ping round trip with its arrival time.
type tunnelRTTSample struct {
	ms float64
	at time.Time
}

// tunnelRTTWindow is one tunnel's sliding window of raw ping samples in
// arrival order. Not safe for concurrent use; tunnelMeter.mu serializes it.
type tunnelRTTWindow struct {
	s []tunnelRTTSample
}

// push records one sample (ms) and evicts what fell out of the window.
// Non-positive samples are ignored.
func (w *tunnelRTTWindow) push(sampleMs float64, now time.Time) {
	if w == nil || sampleMs <= 0 {
		return
	}
	w.s = append(w.s, tunnelRTTSample{ms: sampleMs, at: now})
	cutoff := now.Add(-setTunnelRTTMinWindow())
	i := 0
	for i < len(w.s) && w.s[i].at.Before(cutoff) {
		i++
	}
	if i > 0 {
		w.s = append(w.s[:0], w.s[i:]...)
	}
	if over := len(w.s) - setTunnelRTTSamplesCap(); over > 0 {
		w.s = append(w.s[:0], w.s[over:]...)
	}
}

// minMs returns the smallest sample in the window, or 0. It evicts nothing so read paths
// can call it, and a stale entry only makes parking more conservative.
func (w *tunnelRTTWindow) minMs(now time.Time) float64 {
	if w == nil {
		return 0
	}
	cutoff := now.Add(-setTunnelRTTMinWindow())
	best := 0.0
	for _, s := range w.s {
		if s.at.Before(cutoff) {
			continue
		}
		if best == 0 || s.ms < best {
			best = s.ms
		}
	}
	return best
}

// tunnelCandidate is one tunnel as the promoter sees it.
type tunnelCandidate struct {
	s       *yamux.Session
	rtt     float64
	gp      float64 // delivered goodput, bytes/s
	gpOK    bool    // ...and whether that is a measurement at all
	streams int
	moved   uint64 // bytes the tunnel moved since the previous promoter tick
	// carrying means an open stream, outstanding work or more than tunnel.promote_quiet_bytes
	// since the last tick. Such a tunnel is never swapped.
	carrying bool
	proven   bool // its goodput is measured, so an audition would teach nothing
	// measuredAt is when the goodput estimate last moved (zero means never). Auditions try the
	// oldest first.
	measuredAt time.Time
}

// productive reports whether the tunnel has been MEASURED delivering real
// throughput — the state in which RTT alone may never park it.
func (t tunnelCandidate) productive() bool {
	return t.gpOK && t.gp >= float64(setTunnelPromoteIdleBps())
}

// weakerThan ranks actives for demotion. Unmeasured counts as zero goodput, and a tie at
// zero goes to the longer round trip.
func (t tunnelCandidate) weakerThan(o tunnelCandidate) bool {
	a, b := 0.0, 0.0
	if t.gpOK {
		a = t.gp
	}
	if o.gpOK {
		b = o.gp
	}
	if a != b {
		return a < b
	}
	return t.rtt > o.rtt
}

// chooseSwap demotes the weakest swappable active. When both sides have goodput it alone
// decides, else RTT, and only over an active never measured productive.
func chooseSwap(active, standby []tunnelCandidate) (worst, best *tunnelCandidate, byGoodput bool) {
	for i := range active {
		if active[i].carrying {
			continue
		}
		if worst == nil || active[i].weakerThan(*worst) {
			worst = &active[i]
		}
	}
	if worst == nil {
		return nil, nil, false
	}

	var byGP *tunnelCandidate
	for i := range standby {
		if !standby[i].gpOK || standby[i].gp <= 0 {
			continue
		}
		if byGP == nil || standby[i].gp > byGP.gp {
			byGP = &standby[i]
		}
	}
	if byGP != nil && worst.gpOK {
		if byGP.gp >= setTunnelPromoteGoodputMargin()*worst.gp {
			return worst, byGP, true
		}
		return nil, nil, false
	}

	if worst.productive() {
		// Measured productive, and no standby measurement to beat it with.
		// Latency is not evidence about throughput, so the tick ends here.
		return nil, nil, false
	}
	var byRTT *tunnelCandidate
	for i := range standby {
		if standby[i].rtt <= 0 {
			continue
		}
		if byRTT == nil || standby[i].rtt < byRTT.rtt {
			byRTT = &standby[i]
		}
	}
	if byRTT == nil || worst.rtt < setTunnelPromoteMargin()*byRTT.rtt {
		return nil, nil, false
	}
	return worst, byRTT, false
}

// movedOver reports whether n exceeds the quiet threshold. With limit <= 0 every byte is
// traffic, so a nonsense knob never parks anything.
func movedOver(n uint64, limit int64) bool {
	if limit <= 0 {
		return n > 0
	}
	return n > uint64(limit)
}

// bpsText prints a goodput for an event reason, naming an absence as one.
func bpsText(bps float64, ok bool) string {
	if !ok {
		return "unmeasured"
	}
	return fmt.Sprintf("%.2f MB/s", bps/(1<<20))
}

// swapReason is the park and promote message, giving the deciding statistic, its margin
// and the other one, so a bench row can tell goodput swaps from latency ones.
func swapReason(worst, best *tunnelCandidate, byGoodput bool, since time.Duration) string {
	held := since.Truncate(time.Second)
	if byGoodput {
		ratio := math.Inf(1)
		if worst.gp > 0 {
			ratio = best.gp / worst.gp
		}
		return fmt.Sprintf("promoter: standby goodput beat active by %s (%s vs %s; rtt %.0fms vs %.0fms) for %s",
			ratioText(ratio), bpsText(best.gp, best.gpOK), bpsText(worst.gp, worst.gpOK),
			best.rtt, worst.rtt, held)
	}
	ratio := 0.0
	if best.rtt > 0 {
		ratio = worst.rtt / best.rtt
	}
	return fmt.Sprintf("promoter: standby beat an unproductive active by %s (%.0fms vs %.0fms min-rtt; goodput %s vs %s) for %s",
		ratioText(ratio), best.rtt, worst.rtt,
		bpsText(best.gp, best.gpOK), bpsText(worst.gp, worst.gpOK), held)
}

// ratioText prints a ratio, naming the divide-by-nothing case rather than
// printing "+Infx".
func ratioText(r float64) string {
	if math.IsInf(r, 1) {
		return "any margin (the active delivered nothing)"
	}
	return fmt.Sprintf("%.2fx", r)
}

// maybePromote is one tick, at most one swap, and may arm an audition. It uses the min
// yamux ping, not route_latency_ms, which adds leg 0's return path.
func (c *Client) maybePromote() {
	// Retire dead tunnels before deciding. The promoter often sees the close first, and must
	// not act on a dead tunnel or get ahead of the failover.
	c.sweepClosedTunnels()
	if setPoolFreeze() {
		// pool.freeze stops discretionary swaps and auditions. The sweep above and the failover
		// promote in retireTunnel still run.
		return
	}
	now := time.Now()
	active, standby := c.tunnelCandidates(now)
	if len(active) == 0 || len(standby) == 0 {
		// No active set means the failover path owns the situation; no pool
		// means there is nothing to promote.
		c.clearPromoteClocks()
		return
	}

	worst, best, byGoodput := chooseSwap(active, standby)
	if worst == nil || best == nil {
		// Nobody qualifies this tick, so nobody keeps a clock: an advantage
		// that lapses starts its hold again from zero.
		c.clearPromoteClocks()
		c.armAudition(now, active, standby)
		return
	}

	since, held := c.notePromoteCandidate(best.s, now)
	if !held {
		c.armAudition(now, active, standby)
		return
	}

	reason := swapReason(worst, best, byGoodput, since)
	if tunnelFreezeActive() {
		// tunnel.freeze_active suppresses only this swap (failover still runs). The event records
		// that one qualified, so `mux info` shows what was held back.
		c.noteTunnel(best.s, router.MuxEventTunnelPromoted, "frozen", TunnelRoleStandby)
		c.clearPromoteClocks()
		c.armAudition(now, active, standby)
		return
	}
	// Park first: the active set must never be momentarily two wide, since the
	// picker would stripe a stream onto a tunnel that is about to leave.
	if !c.parkTunnel(worst.s, reason) {
		c.armAudition(now, active, standby)
		return
	}
	c.promoteTunnel(best.s, reason)
	c.clearPromoteClocks()
	c.armAudition(now, active, standby)
}

// sweepClosedTunnels retires closed sessions, promoting standbys, and returns the count.
// Every loop branch calls it so the first tick reacts, and retireTunnel is once-only.
func (c *Client) sweepClosedTunnels() int {
	n := 0
	for _, s := range c.snapshotSessions() {
		if s != nil && s.IsClosed() && c.retireTunnel(s, "tunnel session closed") {
			n++
		}
	}
	return n
}

// tunnelCandidates snapshots tunnels by role, sampling capacity so a lone stream is still
// measured. Standbys that cannot be promoted voluntarily are left out.
func (c *Client) tunnelCandidates(now time.Time) (active, standby []tunnelCandidate) {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		m := c.recvStamp[s]
		if m == nil {
			continue
		}
		streams := s.NumStreams()
		m.sample(now, streams > 0)
		gp, gpOK := m.goodput(now)
		rtt, ok := m.minRTT(now)
		// Bytes since the previous tick. A tunnel seen for the first time has
		// moved nothing KNOWN, not everything it ever moved.
		total := m.rx.Load() + m.tx.Load()
		var moved uint64
		if prev, seen := c.tickBytes[s]; seen && total > prev {
			moved = total - prev
		}
		if c.tickBytes == nil {
			c.tickBytes = make(map[*yamux.Session]uint64)
		}
		c.tickBytes[s] = total
		cand := tunnelCandidate{
			s: s, rtt: rtt, gp: gp, gpOK: gpOK, streams: streams, moved: moved,
			carrying:   streams > 0 || m.outstandingWork() > 0 || movedOver(moved, setTunnelPromoteQuietBytes()),
			proven:     gpOK,
			measuredAt: m.goodputAt(),
		}
		if !c.standby[s] {
			active = append(active, cand)
			continue
		}
		if !ok || m.onBench(now) {
			continue
		}
		if ns := m.stamp.Load(); ns <= 0 || now.Sub(time.Unix(0, ns)) > setStandbyRTTStale() {
			continue
		}
		if at, parked := c.parkedAt[s]; parked && now.Sub(at) < setTunnelParkMinHold() {
			continue
		}
		standby = append(standby, cand)
	}
	return active, standby
}

// notePromoteCandidate extends s's qualifying clock and drops any other's, so tunnels
// taking turns beating the active one never accumulate a hold.
func (c *Client) notePromoteCandidate(s *yamux.Session, now time.Time) (since time.Duration, held bool) {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	if c.promoteSince == nil {
		c.promoteSince = make(map[*yamux.Session]time.Time)
	}
	for k := range c.promoteSince {
		if k != s {
			delete(c.promoteSince, k)
		}
	}
	first, ok := c.promoteSince[s]
	if !ok {
		c.promoteSince[s] = now
		return 0, false
	}
	since = now.Sub(first)
	return since, since >= setTunnelPromoteHold()
}

// clearPromoteClocks forgets every qualifying clock.
func (c *Client) clearPromoteClocks() {
	c.sessionsMu.Lock()
	for k := range c.promoteSince {
		delete(c.promoteSince, k)
	}
	c.sessionsMu.Unlock()
}

// promoteTunnel moves a named standby into the active set and reports whether s was
// standby. Failover uses promoteBestStandby instead.
func (c *Client) promoteTunnel(s *yamux.Session, reason string) bool {
	if s == nil {
		return false
	}
	c.sessionsMu.Lock()
	if !c.standby[s] {
		c.sessionsMu.Unlock()
		return false
	}
	delete(c.standby, s)
	// A tunnel entering the active set is not on offer for an audition.
	delete(c.auditions, s)
	c.sessionsMu.Unlock()
	c.noteTunnel(s, router.MuxEventTunnelPromoted, reason, TunnelRoleActive)
	if c.appCl != nil {
		c.appCl.Log().Infof("Promoted a standby tunnel into the active set (%s); %d active of %d held",
			reason, c.activeLiveCount(), c.liveSessionCount())
	}
	return true
}

// armAudition offers sibling chunk streams to unproven standbys, oldest measured first,
// only when every tunnel, standbys included, is idle.
func (c *Client) armAudition(now time.Time, active, standby []tunnelCandidate) {
	if len(active) == 0 || len(standby) == 0 {
		return
	}
	for _, a := range active {
		if a.carrying {
			return // something is in flight; an audition must not touch it
		}
	}
	for _, sb := range standby {
		if sb.carrying {
			return // a standby mid-audition is in flight too
		}
	}
	// Any standby with unmeasured goodput is a candidate. Screening by RTT first would keep a
	// wide far route unmeasured and never promotable.
	pool := make([]tunnelCandidate, 0, len(standby))
	for _, sb := range standby {
		if sb.proven || sb.rtt <= 0 {
			continue
		}
		pool = append(pool, sb)
	}
	if len(pool) == 0 {
		return
	}
	// Oldest measurement first (never measured is the zero time, so it sorts
	// ahead of everything), ties to the lowest ping.
	slices.SortStableFunc(pool, func(a, b tunnelCandidate) int {
		return cmp.Or(
			a.measuredAt.Compare(b.measuredAt),
			cmp.Compare(a.rtt, b.rtt),
		)
	})

	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	if c.auditions == nil {
		c.auditions = make(map[*yamux.Session]time.Time)
	}
	if c.auditionedAt == nil {
		c.auditionedAt = make(map[*yamux.Session]time.Time)
	}
	// An expired offer nobody took frees its slot; a live one holds it.
	standing := 0
	for s, until := range c.auditions {
		if now.After(until) || s.IsClosed() || !c.standby[s] {
			delete(c.auditions, s)
			continue
		}
		standing++
	}
	room := setTunnelAuditionParallel() - standing
	if room <= 0 {
		return
	}
	for _, sb := range pool {
		if room == 0 {
			return
		}
		if _, armed := c.auditions[sb.s]; armed {
			continue
		}
		if at, seen := c.auditionedAt[sb.s]; seen && now.Sub(at) < setTunnelAuditionEvery() {
			continue
		}
		c.auditions[sb.s] = now.Add(setTunnelAuditionWindow())
		c.auditionedAt[sb.s] = now
		room--
	}
}

// auditionsArmed lists the standby tunnels whose offer is still standing, in
// the session order. Read-only, takes sessionsMu itself.
func (c *Client) auditionsArmed() []*yamux.Session {
	now := time.Now()
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	out := make([]*yamux.Session, 0, len(c.auditions))
	for _, s := range c.sessions {
		if until, armed := c.auditions[s]; armed && !now.After(until) {
			out = append(out, s)
		}
	}
	return out
}

// auditionPickLocked consumes one standing offer, or returns nil. Hold sessionsMu, call it
// only for a sibling stream, and do not retest idleness, as siblings are always busy.
func (c *Client) auditionPickLocked(now time.Time) *yamux.Session {
	for _, s := range c.sessions {
		until, armed := c.auditions[s]
		if !armed {
			continue
		}
		if now.After(until) || s.IsClosed() || !c.standby[s] {
			delete(c.auditions, s)
			continue
		}
		delete(c.auditions, s)
		return s
	}
	return nil
}

// forgetTunnel drops every promoter record for a retired session, so the maps
// do not hold a dead tunnel (and its park hold cannot outlive it).
func (c *Client) forgetTunnel(s *yamux.Session) {
	c.sessionsMu.Lock()
	delete(c.promoteSince, s)
	delete(c.parkedAt, s)
	delete(c.auditionedAt, s)
	delete(c.tickBytes, s)
	delete(c.auditions, s)
	c.sessionsMu.Unlock()
}
