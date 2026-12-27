// Package skysocks pkg/skysocks/spread.go c4-app-proxy — the spread policy.
//
// Per-object chunk placement on tunnels (docs/design/route-spread-policy.md). A ledger
// follows capacity and caps shares. With no knob set, pickSessionFor still chooses.
package skysocks

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// spreadDir is the direction whose capacity the planner weighs. They are measured apart,
// so a striped upload must use the upload estimate (issue #5002).
type spreadDir int

const (
	spreadDown spreadDir = iota // range-split chunks: the exit sends
	spreadUp                    // striped-upload chunks: we send
)

// spreadPolicy is the four knobs read as one, once per object.
type spreadPolicy struct {
	// maxShare is the largest fraction of the object one tunnel may carry;
	// 1 (the default) caps nothing.
	maxShare float64
	// minRoutes is how many active tunnels the object must spread over (0 means no floor).
	// It is met by promoting standbys, never by dialing.
	minRoutes int
	// endgame duplicates the tail chunks on the fastest idle tunnel.
	endgame bool
	// even weighs every tunnel alike instead of by measured capacity — the
	// privacy end of the performance↔privacy spectrum.
	even bool
}

// spreadPolicyNow reads the knobs.
func spreadPolicyNow() spreadPolicy {
	return spreadPolicy{
		maxShare:  setSpreadMaxShare(),
		minRoutes: setSpreadMinRoutes(),
		endgame:   setSpreadEndgame(),
		even:      setSpreadWeight() == skysettings.SpreadWeightEven,
	}
}

// steers reports whether the policy changes any placement. If not, the planner defers to
// pickSessionFor, so off is the old code path.
func (p spreadPolicy) steers() bool {
	return p.capped() || p.minRoutes > 0 || p.endgame || p.even
}

// capped reports whether max_share bounds anything.
func (p spreadPolicy) capped() bool { return p.maxShare > 0 && p.maxShare < 1 }

// spreadChoose picks the tunnel furthest below its weight share, or -1. max_share never
// stalls an object, and an unmeasured tunnel with no prior gets one probe chunk.
func spreadChoose(capsBps, priorBps []float64, carried []int64, elsewhere int64, p spreadPolicy) int {
	if len(capsBps) == 0 || len(capsBps) != len(carried) {
		return -1
	}
	// One row per tunnel, so the weight, the bytes and the eligibility are
	// never indexed out of four separate slices.
	type lane struct {
		weight   float64
		measured float64
		carried  int64
		probe    bool
		spent    bool // a probe that has had its one chunk
		capped   bool // at or over max_share of the bytes placed
	}
	lanes := make([]lane, len(capsBps))
	// 1. Weights. A probe borrows the smallest positive weight, as an unknown route is worth
	// no more than the least of the known ones.
	least := 0.0
	for i, c := range capsBps {
		w := c
		if w <= 0 && i < len(priorBps) {
			w = priorBps[i]
		}
		lanes[i] = lane{weight: w, measured: c, carried: carried[i], probe: w <= 0}
		if p.even && w > 0 {
			lanes[i].weight = 1
		}
		if lanes[i].weight > 0 && (least == 0 || lanes[i].weight < least) {
			least = lanes[i].weight
		}
	}
	if least <= 0 {
		least = 1 // nothing is known about anything: one weight fits all
	}
	// 2. the cap and the probe bound, applied against the bytes placed so far.
	total := elsewhere
	for _, l := range lanes {
		total += l.carried
	}
	eligible, underCap := 0, 0
	for i := range lanes {
		if p.capped() && total > 0 && float64(lanes[i].carried) >= p.maxShare*float64(total) {
			lanes[i].capped = true
		} else {
			underCap++
		}
		if lanes[i].probe {
			lanes[i].weight = least
			// The one probe chunk: once it has carried anything for this
			// object it sits out until a measurement gives it a real weight.
			lanes[i].spent = lanes[i].carried > 0
		}
		if !lanes[i].capped && !lanes[i].spent {
			eligible++
		}
	}
	// 3. the deepest deficit wins. With nothing eligible the probe bound is
	// waived first, and the cap only when every tunnel is at or over it.
	idx := -1
	bestScore, bestCap := 0.0, 0.0
	for i, l := range lanes {
		if l.capped && underCap > 0 {
			continue
		}
		if l.spent && eligible > 0 {
			continue
		}
		score := float64(l.carried) / l.weight
		if idx == -1 || score < bestScore || (score == bestScore && l.measured > bestCap) {
			idx, bestScore, bestCap = i, score, l.measured
		}
	}
	return idx
}

// spreadDuplicates is the endgame test. With fewer chunks left than tunnels, duplicate
// them, at most once each, so a slow tunnel does not decide when the object finishes.
func spreadDuplicates(remaining, active int, p spreadPolicy) bool {
	return p.endgame && remaining > 0 && active > 1 && remaining < active
}

// spreadShare is one tunnel's take of one object, for the completion log line
// and for the tests that assert the bound.
type spreadShare struct {
	sess  *yamux.Session
	port  uint16
	bytes int64
}

// spreadPlanner is one object's assignment ledger. Safe for concurrent use:
// every chunk goroutine picks and settles through it.
type spreadPlanner struct {
	c   *Client
	dir spreadDir
	pol spreadPolicy

	mu    sync.Mutex
	bytes map[*yamux.Session]int64
	order []*yamux.Session
}

// newSpreadPlanner snapshots the policy once per object, so a knob moved mid-object is not
// applied to shares built up under the old one.
func (c *Client) newSpreadPlanner(dir spreadDir) *spreadPlanner {
	return &spreadPlanner{c: c, dir: dir, pol: spreadPolicyNow(), bytes: map[*yamux.Session]int64{}}
}

// ensureRoutes applies min_routes before the first chunk goes out, by promoting
// standby tunnels. It reports the active width it achieved.
func (p *spreadPlanner) ensureRoutes() int {
	if p == nil || p.c == nil || p.pol.minRoutes < 2 {
		return 0
	}
	return p.c.ensureMinRoutes(p.pol.minRoutes, p.dir, "spread.min_routes")
}

// pick chooses and books size in one critical section, or a burst would all pick one
// tunnel. nil defers to pickSessionFor. Call uncharge if the chunk never goes out.
func (p *spreadPlanner) pick(size int64) *yamux.Session {
	if p == nil || p.c == nil || !p.pol.steers() {
		return nil
	}
	sessions, caps, priors := p.c.spreadCandidates(p.dir)
	// A short set is re-read even when this pick promoted nothing: a
	// concurrent pick may have promoted the standby this one saw (#5383).
	if p.refillRoutes(len(sessions)) || len(sessions) < p.pol.minRoutes {
		sessions, caps, priors = p.c.spreadCandidates(p.dir)
	}
	if len(sessions) < 2 {
		return nil
	}
	carried := make([]int64, len(sessions))
	p.mu.Lock()
	defer p.mu.Unlock()
	var elsewhere int64
	for _, n := range p.bytes {
		elsewhere += n
	}
	for i, s := range sessions {
		carried[i] = p.bytes[s]
		elsewhere -= p.bytes[s]
	}
	i := spreadChoose(caps, priors, carried, elsewhere, p.pol)
	if i < 0 {
		return nil
	}
	p.chargeLocked(sessions[i], size)
	return sessions[i]
}

// refillRoutes holds min_routes mid-object, or max_share gets waived. It sweeps closed
// tunnels and promotes standbys, never dials, and reports whether the set changed.
func (p *spreadPlanner) refillRoutes(have int) bool {
	if p.pol.minRoutes < 2 || have >= p.pol.minRoutes {
		return false
	}
	changed := p.c.sweepClosedTunnels() > 0
	for have < p.pol.minRoutes {
		if p.c.promoteFastestStandby(p.dir, "spread.min_routes: a route left mid-object") == nil {
			break
		}
		changed = true
		have++
	}
	return changed
}

// pickIdle returns the fastest tunnel with no stream (measured capacity, else prior) for
// an endgame duplicate, or nil when all are busy.
func (p *spreadPlanner) pickIdle() *yamux.Session {
	if p == nil || p.c == nil {
		return nil
	}
	sessions, caps, priors := p.c.spreadCandidates(p.dir)
	var (
		best  *yamux.Session
		bestC = -1.0
	)
	for i, s := range sessions {
		if s.NumStreams() > 0 {
			continue
		}
		rate := caps[i]
		if rate <= 0 {
			rate = priors[i]
		}
		if rate > bestC {
			best, bestC = s, rate
		}
	}
	return best
}

// charge books n bytes at admission, so concurrent picks do not all land on a tunnel that
// has not moved a byte yet.
func (p *spreadPlanner) charge(s *yamux.Session, n int64) {
	if p == nil || s == nil {
		return
	}
	p.mu.Lock()
	p.chargeLocked(s, n)
	p.mu.Unlock()
}

// chargeLocked is charge with p.mu already held, so a pick can book what it
// chose without letting go of the ledger in between.
func (p *spreadPlanner) chargeLocked(s *yamux.Session, n int64) {
	if n <= 0 {
		return
	}
	if _, seen := p.bytes[s]; !seen {
		p.order = append(p.order, s)
	}
	p.bytes[s] += n
}

// uncharge releases a reservation that never reached the wire, or phantom bytes would
// steer the object away from that tunnel and inflate its share.
func (p *spreadPlanner) uncharge(s *yamux.Session, n int64) {
	if p == nil || s == nil || n <= 0 {
		return
	}
	p.mu.Lock()
	if p.bytes[s] -= n; p.bytes[s] < 0 {
		p.bytes[s] = 0
	}
	p.mu.Unlock()
}

// settle corrects the reservation to the bytes actually carried, which is nothing for a
// failed attempt.
func (p *spreadPlanner) settle(s *yamux.Session, reserved, actual int64) {
	if p == nil || s == nil || reserved == actual {
		return
	}
	p.mu.Lock()
	p.bytes[s] += actual - reserved
	if p.bytes[s] < 0 {
		p.bytes[s] = 0
	}
	p.mu.Unlock()
}

// shares snapshots the ledger, biggest first.
func (p *spreadPlanner) shares() []spreadShare {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	out := make([]spreadShare, 0, len(p.order))
	for _, s := range p.order {
		out = append(out, spreadShare{sess: s, port: p.c.tunnelPort(s), bytes: p.bytes[s]})
	}
	p.mu.Unlock()
	slices.SortFunc(out, func(a, b spreadShare) int {
		return cmp.Compare(b.bytes, a.bytes)
	})
	return out
}

// sharesLine renders `shares=<port>:<pct>,...` for the completion log, which is matched
// against the bench's carrier.tsv (bench/direction.sh).
func (p *spreadPlanner) sharesLine() string {
	sh := p.shares()
	var total int64
	for _, s := range sh {
		total += s.bytes
	}
	if total <= 0 {
		return "shares=none"
	}
	parts := make([]string, 0, len(sh))
	for _, s := range sh {
		parts = append(parts, fmt.Sprintf("%d:%.0f%%", s.port, 100*float64(s.bytes)/float64(total)))
	}
	return "shares=" + strings.Join(parts, ",")
}

// topShare is the largest single tunnel's fraction of the object, 0 when
// nothing was booked. It is the number criterion 10 bounds.
func (p *spreadPlanner) topShare() float64 {
	sh := p.shares()
	var total, top int64
	for _, s := range sh {
		total += s.bytes
		if s.bytes > top {
			top = s.bytes
		}
	}
	if total <= 0 {
		return 0
	}
	return float64(top) / float64(total)
}

// recordSpread publishes the finished object's ledger on the client for the status surface
// and tests.
func (c *Client) recordSpread(pl *spreadPlanner) {
	if pl != nil {
		c.spreadLast.Store(pl)
	}
}

// lastSpread returns the ledger of the most recently completed split download
// or striped upload, or nil when none has completed.
func (c *Client) lastSpread() *spreadPlanner {
	pl, _ := c.spreadLast.Load().(*spreadPlanner)
	return pl
}

// spreadCandidates lists live, active, unbenched, unsnubbed tunnels in session order, with
// capacity (0 if unsampled) and prior kept apart so the planner can tell them apart.
func (c *Client) spreadCandidates(dir spreadDir) (sessions []*yamux.Session, capsBps, priorBps []float64) {
	now := time.Now()
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || c.standby[s] {
			continue
		}
		if c.draining[s] {
			// The shape wants this tunnel parked, so it finishes what it holds and gets nothing new
			// (client_shape.go markDraining).
			continue
		}
		m := c.recvStamp[s]
		if m != nil && (m.onBench(now) || m.snubSitOut()) {
			continue
		}
		var bps, prior float64
		if m != nil {
			m.sample(now, s.NumStreams() > 0)
			bps, _ = m.capacityDir(now, dir == spreadUp)
			prior = m.prior()
		}
		sessions = append(sessions, s)
		capsBps = append(capsBps, bps)
		priorBps = append(priorBps, prior)
	}
	return sessions, capsBps, priorBps
}

// tunnelPort is the local route-group port a tunnel was dialed from, shared with the
// bench's carrier.tsv. It is 0 when the conn is not an app conn.
func (c *Client) tunnelPort(s *yamux.Session) uint16 {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	if m := c.recvStamp[s]; m != nil {
		return uint16(m.port)
	}
	return 0
}

// ensureMinRoutes promotes standbys, fastest capacity first, until n are active, and
// returns the width reached. It never dials.
func (c *Client) ensureMinRoutes(n int, dir spreadDir, reason string) int {
	held := c.liveSessionCount()
	for i := 0; i <= held; i++ {
		if c.activeLiveCount() >= n {
			break
		}
		if c.promoteFastestStandby(dir, reason) == nil {
			break
		}
	}
	return c.activeLiveCount()
}

// medianMeasured is the median positive capacity, or 0. A small striped upload credits
// unknown tunnels with it, since crediting them the best makes the object slow.
func medianMeasured(capsBps []float64) float64 {
	seen := make([]float64, 0, len(capsBps))
	for _, c := range capsBps {
		if c > 0 {
			seen = append(seen, c)
		}
	}
	if len(seen) == 0 {
		return 0
	}
	slices.Sort(seen)
	if n := len(seen); n%2 == 1 {
		return seen[n/2]
	}
	return (seen[len(seen)/2-1] + seen[len(seen)/2]) / 2
}

// spreadBurst places n chunks of an object admitted all at once, by capacity (unmeasured
// weighs the median), capping slow tunnels. The last chunk goes to the fastest.
func spreadBurst(capsBps []float64, n int) []int {
	k := len(capsBps)
	if n <= 0 || k == 0 {
		return nil
	}
	credit := medianMeasured(capsBps)
	if credit <= 0 || k == 1 {
		// Nothing proven anywhere (or nowhere else to put a chunk): equal
		// shares, which is what the picker's fewest-streams rule already does.
		out := make([]int, n)
		for i := range out {
			out[i] = i % k
		}
		return out
	}
	weights := make([]float64, k)
	total, fastest := 0.0, 0
	for i, c := range capsBps {
		weights[i] = c
		if weights[i] <= 0 {
			weights[i] = credit
		}
		total += weights[i]
		if weights[i] > weights[fastest] {
			fastest = i
		}
	}
	counts := seatsByRemainder(weights, total, n)
	// The cap, and the fastest tunnel absorbing what it leaves over.
	left := n
	for i := range counts {
		if i == fastest {
			continue
		}
		if capped := int(float64(n) * weights[i] / total); counts[i] > capped {
			counts[i] = capped
		}
		left -= counts[i]
	}
	counts[fastest] = left
	// Slowest first, so the object's last chunk is the fastest tunnel's.
	order := make([]int, k)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		return cmp.Compare(weights[x], weights[y])
	})
	out := make([]int, 0, n)
	for _, lane := range order {
		for j := 0; j < counts[lane]; j++ {
			out = append(out, lane)
		}
	}
	return out
}

// seatsByRemainder apportions n seats by Hamilton's method (ties to heavier weight, then
// lower index). spreadBurst applies its per-tunnel cap afterwards.
func seatsByRemainder(weights []float64, total float64, n int) []int {
	counts := make([]int, len(weights))
	if total <= 0 {
		return counts
	}
	type rem struct {
		i    int
		frac float64
		w    float64
	}
	rems := make([]rem, 0, len(weights))
	seated := 0
	for i, w := range weights {
		q := float64(n) * w / total
		counts[i] = int(q)
		seated += counts[i]
		rems = append(rems, rem{i: i, frac: q - float64(counts[i]), w: w})
	}
	slices.SortStableFunc(rems, func(x, y rem) int {
		return cmp.Or(
			cmp.Compare(y.frac, x.frac),
			cmp.Compare(y.w, x.w),
		)
	})
	for j := 0; seated < n && j < len(rems); j++ {
		counts[rems[j].i]++
		seated++
	}
	return counts
}
