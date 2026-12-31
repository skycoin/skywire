// Package skysocks pkg/skysocks/client.go c4-app-proxy
package skysocks

import (
	"bytes"
	"cmp"
	"crypto/sha1" //nolint:gosec // RFC6455 mandates SHA-1 for the WebSocket accept key
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ipc "github.com/0magnet/golang-ipc"
	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/proxyinterstitial"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/tpviz/netview"
)

// muxStreamWindowBytes raises yamux's 256 KB stream window, which over a mesh RTT of up to
// 1 s caps a stream near 256 KB/s. The receiver's window governs each direction.
const muxStreamWindowBytes = 16 * 1024 * 1024

// muxConnWriteTimeout replaces yamux's 10s write timeout, which reset healthy saturated
// uploads. Keep it above sessionHardDeadWindow so keepalive decides death.
const muxConnWriteTimeout = 60 * time.Second

// Client is a multiplexing yamux proxy client striping connections over N tunnels, default
// 1, as in docs/mux_aggregation_rfc.md. Dead tunnels are re-dialed.
type Client struct {
	appCl *app.Client
	// sessions holds the live tunnels (>=1). Guarded by sessionsMu because
	// AddTunnel appends while the accept loop / keepalive read concurrently.
	sessions   []*yamux.Session
	sessionsMu sync.Mutex
	// recvStamp maps each tunnel to its meter of bytes and capacity. Arriving bytes count as
	// liveness, as pongs queue behind bulk data. Guarded by sessionsMu.
	recvStamp map[*yamux.Session]*tunnelMeter
	listener  net.Listener
	once      sync.Once
	closeC    chan struct{}
	// keepAliveDone is closed when sessionKeepAliveLoop returns, so a caller can
	// join the loop before tearing down what it depends on.
	keepAliveDone chan struct{}

	// probeInterval and hardDeadWindow are per-client copies of the liveness tunables, set
	// before the keepalive loop starts, as reading the globals raced across tests.
	probeInterval  time.Duration
	hardDeadWindow time.Duration
	// probeFailWin is the per-client copy of sessionProbeFailWindow, how long a ping may go
	// unanswered before it is a failed probe. See tunnel_liveness.go.
	probeFailWin time.Duration

	// exitOpenTimeouts counts exit opens that timed out. It is kept here too because retired
	// tunnels drop their meters and the count must not go backwards.
	exitOpenTimeouts atomic.Uint64

	// firstByteStalls counts :443 streams cut because the exit sent nothing after
	// the browser spoke (first_byte.go).
	firstByteStalls atomic.Uint64

	// sniffTimeout overrides tunnel.exit_open_timeout and is zero in production. It is a field
	// because a package var raced across tests.
	sniffTimeout time.Duration

	// streams tracks open tunneled streams with per-stream byte counts and rate for the status
	// page.
	streamsMu sync.Mutex
	streams   map[streamKey]streamMeta

	// accept counts what the SOCKS accept path did before a connection ever
	// becomes a row in streams — see accept_stats.go.
	accept acceptStats

	// Tunnel liveness (docs/mux_aggregation_rfc.md steps 3-4). When live tunnels drop below
	// target, redial (wired by SetTunnelRedial) replaces one at a time, with backoff.
	redialMu       sync.Mutex
	target         int
	redial         func() (net.Conn, error)
	redialFails    int
	redialInFlight atomic.Bool

	// rs configures transparent HTTP range-splitting over several tunnels (see rangesplit.go),
	// on by default.
	rs rangeSplitConfig

	// resolvers serve mesh names over the app's data plane with no exit (localresolver.go). The
	// app wires it (SetLocalResolvers). It is atomic as every connection reads it.
	resolvers atomic.Pointer[LocalResolvers]
	// resolverRefresh re-reads the published resolvers on the keepalive tick, and
	// resolverRefreshedAt bounds how often (see pullLocalResolvers).
	resolverRefresh     atomic.Pointer[resolverRefresher]
	resolverRefreshedAt time.Time

	// rsActive, rsSplits, rsChunks and rsBytes are range-split counters for the status page.
	// rsActive is in flight and the rest are totals, all atomic.
	rsActive atomic.Int64
	rsSplits atomic.Uint64
	rsChunks atomic.Uint64
	rsBytes  atomic.Uint64
	// rsBackoffs counts the retry backoffs range chunks slept. A free retry
	// (freeRetry) never adds to it.
	rsBackoffs atomic.Uint64

	// spreadLast holds the *spreadPlanner of the last completed split or striped transfer. It
	// is replaced whole, so shares never mix two objects.
	spreadLast atomic.Value

	// standby marks pool tunnels that are pinged but carry no streams unless nothing else is
	// live. Guarded by sessionsMu, and absent means active.
	standby map[*yamux.Session]bool

	// Standby pool fill, under redialMu. It runs only while armed, disarms when no disjoint
	// first hop is left, retries failures a bounded number of times, and never loops (#4325).
	poolDial func() (net.Conn, error)
	poolMax  int
	// poolAuto sizes the pool to one tunnel per disjoint route, up to pool.size_cap, which also
	// applies until the visor reports poolRouteBound. It is the default.
	poolAuto          bool
	poolRouteBound    int
	poolArmed         bool
	poolFails         int
	poolRetryAt       time.Time
	poolRetryRound    int
	poolSettledAt     time.Time
	poolSettledN      int
	poolSettledReason string
	poolSettledLogged bool
	// poolFillInFlight counts running pool dials, bounded by router.SetupFillInflight().
	// Concurrent dials let the setup dialer batch them.
	poolFillInFlight atomic.Int32

	// muxNote reports a tunnel switch to the visor, nil meaning none. Calls go through muxNoteC
	// so a slow visor cannot stall the keepalive loop, and drop when full.
	muxNote  func(port routing.Port, event, reason, role string) error
	muxNoteC chan tunnelNote

	// appSettings pulls the live knobs and one-shot ops the visor holds for this app, nil with
	// no visor. settingsApplied and opsApplied report back what was applied.
	appSettings     func(applied, opsApplied uint64) (map[string]int64, map[string]string, []appserver.AppOp, uint64, error)
	settingsApplied uint64
	opsApplied      uint64

	// Promoter hysteresis (tunnel_promoter.go), under sessionsMu. promoteSince and parkedAt
	// damp the park and promote flapping seen in #4968.
	promoteSince map[*yamux.Session]time.Time
	parkedAt     map[*yamux.Session]time.Time
	// tickBytes is each tunnel's rx+tx at the last promoter tick, to detect a transfer. Stream
	// counts read idle between range chunks and would park a delivering tunnel.
	tickBytes map[*yamux.Session]uint64

	// auditions maps standby tunnels offered one sibling stream, to the offer's expiry, so
	// their capacity gets measured. Offers are armed only while nothing is busy.
	auditions    map[*yamux.Session]time.Time
	auditionedAt map[*yamux.Session]time.Time

	// appProxyStatus pulls the visor's tunnel snapshot, the source of capacity priors, nil with
	// no visor. priorsAt is used only by the keepalive loop.
	appProxyStatus func() (proxystatus.Snapshot, error)
	priorsAt       time.Time

	// shapeTunnels and shapeSource are the router's explicit mux.shape, which the active set
	// follows instead of tunnel.count. Guarded by redialMu.
	shapeTunnels int
	shapeSource  string

	// reserves are chains the router split into standby (tunnel_adopt.go), and adoptFn makes
	// one active. Both under redialMu, and adoptInFlight allows one at a time.
	reserves      []legReserve
	adoptFn       func(port uint16) (net.Conn, error)
	adoptInFlight atomic.Bool
	// adoptHeldUntil: no adoption before this (tunnel.adopt_refused_hold after
	// a refusal). Guarded by redialMu.
	adoptHeldUntil time.Time

	// draining holds active tunnels to park that still carry streams. They get no new streams
	// and are parked once idle. Guarded by sessionsMu.
	draining map[*yamux.Session]bool
}

// tunnelNote is one queued mux event on its way to the visor.
type tunnelNote struct {
	port   routing.Port
	event  string
	reason string
	role   string
}

// Tunnel roles reported to the visor at dial time. They are the dialing end's own labels,
// so an exit cannot tell which tunnels are standby.
const (
	// TunnelRoleActive is a tunnel the picker may put streams on.
	TunnelRoleActive = "active"
	// TunnelRoleStandby is a tunnel held open, kept alive and measured, but
	// carrying no streams while an active tunnel is live.
	TunnelRoleStandby = "standby"
)

// DialTunnelRole returns the role for one dial, which the router needs at dial time to
// widen a group. A single unrouted tunnel gets none.
func DialTunnelRole(tunnels int, routed, standby bool) string {
	if standby {
		return TunnelRoleStandby
	}
	if tunnels > 1 || routed {
		return TunnelRoleActive
	}
	return ""
}

// streamKey names an open stream. Every tunnel counts its ids from the same start.
type streamKey struct {
	tunnel *yamux.Session
	id     uint32
}

// streamMeta is the status page detail of an open stream. Its rate fields change only under
// streamsMu, in streamSnapshot.
type streamMeta struct {
	target string
	since  time.Time
	sent   *atomic.Uint64 // cumulative bytes browser→exit (up)
	recv   *atomic.Uint64 // cumulative bytes exit→browser (down)

	// Rate sampling state (guarded by streamsMu, advanced in streamSnapshot).
	lastSent   uint64    // sent counter at the last rate sample
	lastRecv   uint64    // recv counter at the last rate sample
	lastSample time.Time // wall time of the last rate sample
	upRate     float64   // smoothed up rate, bytes/sec (EWMA)
	downRate   float64   // smoothed down rate, bytes/sec (EWMA)
}

// countingConn meters bytes on a conn, rd for reads (down) and wr for writes (up),
// including partial ones.
type countingConn struct {
	net.Conn
	rd *atomic.Uint64
	wr *atomic.Uint64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.rd.Add(uint64(n))
	}
	return n, err
}

// Unwrap returns the metered conn, so a caller that needs the yamux stream
// itself — to find the tunnel under it (sessionOf) — can see past the meter.
func (c *countingConn) Unwrap() net.Conn { return c.Conn }

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.wr.Add(uint64(n))
	}
	return n, err
}

// errAllTunnelsDown is the synthetic stream-open error when every tunnel is closed, driving
// the route-down interstitial and reconnect.
var errAllTunnelsDown = errors.New("all tunnels to the exit are down")

// recvStampConn stamps the time of each successful read and write, so keepalive does not
// retire a busy tunnel. Uploads need the writes, as pings cannot get through.
type recvStampConn struct {
	net.Conn
	m *tunnelMeter
}

func (c *recvStampConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.m.stamp.Store(time.Now().UnixNano())
		c.m.rx.Add(uint64(n)) //nolint:gosec // n > 0
	}
	return n, err
}

func (c *recvStampConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.m.stamp.Store(time.Now().UnixNano())
		c.m.tx.Add(uint64(n)) //nolint:gosec // n > 0
	}
	return n, err
}

// tunnelMeter meters one tunnel's bytes and the peak capacity it shows while carrying
// streams. Idle windows are noise and are ignored, or tunnels would starve.
type tunnelMeter struct {
	stamp atomic.Int64
	rx    atomic.Uint64
	tx    atomic.Uint64

	// port is the local port the tunnel was dialed from, its name to the visor. It is set once
	// and is 0 for non-app conns, which report no events.
	port routing.Port

	// openTimeouts counts exit-open timeouts and penaltyUntil (UnixNano, 0 for none) is when
	// the tunnel may be picked again. See exitOpenPenalty.
	openTimeouts atomic.Uint64
	penaltyUntil atomic.Int64

	// Snub state (tunnel_snub.go), atomic because the keepalive loop reads it while chunk
	// goroutines write it.
	outstanding atomic.Int64
	lastByteAt  atomic.Int64
	lastAckAt   atomic.Int64
	workAt      atomic.Int64
	snubUntil   atomic.Int64
	probing     atomic.Bool

	mu       sync.Mutex
	lastAt   time.Time
	lastRx   uint64
	lastTx   uint64
	busyAt   time.Time // when a busy window last updated the estimates
	rxCapBps float64
	txCapBps float64
	// rttMs is the EWMA of yamux ping RTT in ms, 0 if never measured. Lone streams are picked
	// on it, see pickSessionFor.
	rttMs float64
	// rttWin keeps raw pings for the windowed minimum the promoter swaps on, since queuing
	// under load inflates the EWMA.
	rttWin tunnelRTTWindow
	// gpBps is delivered goodput in bytes/s over carrying windows, zeros included, unlike the
	// peak caps. The promoter parks on this, since a low RTT does not mean fast delivery.
	gpBps  float64
	gpAt   time.Time
	gpWins int
	// priorBps is the capacity expected from the hop transports (tunnelPriorBps), used only
	// until measured, so an unmeasured standby is not credited the best capacity.
	priorBps float64
	// snubC is closed while the tunnel is snubbed and replaced on un-snub, so chunks can select
	// on it. Guarded by mu.
	snubC chan struct{}
}

// tunnelRTTAlpha is the weight of a new ping in the RTT EWMA. The first sample seeds it
// whole, as the number is used from the first pick.
const tunnelRTTAlpha = 0.25

// recordRTT folds one yamux ping round-trip into the tunnel's RTT estimate.
func (m *tunnelMeter) recordRTT(d time.Duration) {
	if d <= 0 {
		return
	}
	ms := float64(d) / float64(time.Millisecond)
	m.mu.Lock()
	if m.rttMs == 0 {
		m.rttMs = ms
	} else {
		m.rttMs += setTunnelRTTAlpha() * (ms - m.rttMs)
	}
	m.rttWin.push(ms, time.Now())
	m.mu.Unlock()
}

// minRTT returns the smallest ping in the promoter's window, if any. Swaps are judged on
// it, not the EWMA, see tunnelRTTWindow.
func (m *tunnelMeter) minRTT(now time.Time) (ms float64, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms = m.rttWin.minMs(now)
	return ms, ms > 0
}

// rtt returns the tunnel's measured round-trip time in milliseconds; ok is
// false when it has never been pinged.
func (m *tunnelMeter) rtt() (ms float64, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rttMs, m.rttMs > 0
}

// meterSampleMin is the shortest sample interval, meterCapDecay the per-sample decay while
// busy, and meterFresh how long an estimate holds for an idle tunnel.
const (
	meterSampleMin = 500 * time.Millisecond
	meterCapDecay  = 0.9
	meterFresh     = 2 * time.Second
)

// sample folds new bytes into the capacity estimates when busy. A direction decays only if
// it moved bytes, or both decay if neither did, as in a stall.
func (m *tunnelMeter) sample(now time.Time, busy bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rx, tx := m.rx.Load(), m.tx.Load()
	if m.lastAt.IsZero() {
		m.lastAt, m.lastRx, m.lastTx = now, rx, tx
		return
	}
	dt := now.Sub(m.lastAt)
	if dt < setMeterSampleMin() {
		return
	}
	secs := dt.Seconds()
	rxRate := float64(rx-m.lastRx) / secs
	txRate := float64(tx-m.lastTx) / secs
	// Count the window as busy if work was held at any point, since fast tunnels finish chunks
	// between samples and would never be measured.
	busy = busy || m.outstanding.Load() > 0 || m.workAt.Load() >= m.lastAt.UnixNano()
	m.lastAt, m.lastRx, m.lastTx = now, rx, tx
	if !busy {
		return
	}
	m.busyAt = now
	// Each carrying window is one goodput sample, and one that delivered nothing counts as
	// zero.
	if rate := rxRate + txRate; m.gpWins == 0 {
		m.gpBps, m.gpWins, m.gpAt = rate, 1, now
	} else {
		m.gpBps += setTunnelGoodputAlpha() * (rate - m.gpBps)
		m.gpWins++
		m.gpAt = now
	}
	stalled := rxRate <= 0 && txRate <= 0
	if rxRate > 0 || stalled {
		m.rxCapBps *= setMeterCapDecay()
	}
	if txRate > 0 || stalled {
		m.txCapBps *= setMeterCapDecay()
	}
	if rxRate > m.rxCapBps {
		m.rxCapBps = rxRate
	}
	if txRate > m.txCapBps {
		m.txCapBps = txRate
	}
}

// exitOpenPenalty benches a tunnel after an exit open times out, as yamux sees no error and
// picks would return to it. It never applies to the only live tunnel.
const exitOpenPenalty = 10 * time.Second

// bench charges an exit-open timeout to the tunnel and benches it for
// exitOpenPenalty.
func (m *tunnelMeter) bench(now time.Time) {
	m.openTimeouts.Add(1)
	m.penaltyUntil.Store(now.Add(setExitOpenPenalty()).UnixNano())
}

// unbench returns the tunnel to the picks; called when an exit open on it
// succeeds.
func (m *tunnelMeter) unbench() { m.penaltyUntil.Store(0) }

// onBench reports whether the tunnel is still benched at now.
func (m *tunnelMeter) onBench(now time.Time) bool {
	until := m.penaltyUntil.Load()
	return until > 0 && now.UnixNano() < until
}

// capacity returns proven download capacity in bytes/s, 0 if none. fresh means updated
// within meterFresh.
func (m *tunnelMeter) capacity(now time.Time) (bps float64, fresh bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fresh = !m.busyAt.IsZero() && now.Sub(m.busyAt) <= setMeterFresh()
	return m.rxCapBps, fresh
}

// goodput returns delivered bytes/s. ok needs tunnel.goodput_min_windows windows within
// tunnel.goodput_fresh, and the value may then be zero.
func (m *tunnelMeter) goodput(now time.Time) (bps float64, ok bool) {
	if m == nil {
		return 0, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gpAt.IsZero() || m.gpWins < setTunnelGoodputMinWindows() {
		return 0, false
	}
	if now.Sub(m.gpAt) > setTunnelGoodputFresh() {
		return m.gpBps, false
	}
	return m.gpBps, true
}

// goodputAt is when the goodput estimate last moved, zero if never. The audition offers the
// oldest measurements first.
func (m *tunnelMeter) goodputAt() time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gpAt
}

// capacityTx returns proven upload capacity in bytes/s, 0 if none. fresh means updated
// within meterFresh.
func (m *tunnelMeter) capacityTx(now time.Time) (bps float64, fresh bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fresh = !m.busyAt.IsZero() && now.Sub(m.busyAt) <= setMeterFresh()
	return m.txCapBps, fresh
}

// capacityDir returns proven capacity in the direction a chunk will use, upload for a
// striped PUT and download for a range GET.
func (m *tunnelMeter) capacityDir(now time.Time, up bool) (bps float64, fresh bool) {
	if up {
		return m.capacityTx(now)
	}
	return m.capacity(now)
}

// setPrior installs the tunnel's capacity prior (bytes/s; <= 0 clears it).
func (m *tunnelMeter) setPrior(bps float64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if bps < 0 {
		bps = 0
	}
	m.priorBps = bps
	m.mu.Unlock()
}

// prior returns the tunnel's capacity prior, 0 when it has none.
func (m *tunnelMeter) prior() float64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.priorBps
}

// capacityOrPrior returns measured capacity in dir, else the prior with prior=true, which
// is not evidence. bps 0 means the tunnel is owed one probe chunk.
func (m *tunnelMeter) capacityOrPrior(now time.Time, up bool) (bps float64, fresh, prior bool) {
	if m == nil {
		return 0, false, false
	}
	bps, fresh = m.capacityDir(now, up)
	if bps > 0 {
		return bps, fresh, false
	}
	if p := m.prior(); p > 0 {
		return p, false, true
	}
	return 0, false, false
}

// pickDir is what a new stream mostly does. Only range chunks are capacity weighted, and
// lone streams want the lowest latency, as the request is unknown at pick time.
type pickDir int

const (
	pickAny  pickDir = iota // a lone stream (browser connection, upload): lowest RTT wins
	pickRecv                // a range chunk: the tunnel will mostly deliver
	pickSend                // a striped-upload chunk: the tunnel will mostly send
)

// up reports whether the pick weighs upload capacity, which is measured separately and can
// differ fourfold from download.
func (d pickDir) up() bool { return d == pickSend }

// pickKind says whether a stream is lone or one of several parallel chunk streams. Only the
// latter may take a standby's audition offer, as a lone one would stall the browser.
type pickKind int

const (
	pickLone    pickKind = iota // the entry stream, a rescue tail, an upload probe/replay
	pickSibling                 // one of several parallel chunk streams
)

// newYamuxSession wraps a dialed conn in a metered yamux client session with skysocks's
// window. NewClient and AddTunnel share it.
func newYamuxSession(conn net.Conn) (*yamux.Session, *tunnelMeter, error) {
	m := new(tunnelMeter)
	m.port = tunnelLocalPort(conn)
	sessionCfg := yamux.DefaultConfig()
	sessionCfg.EnableKeepAlive = false
	sessionCfg.MaxStreamWindowSize = muxStreamWindowBytes
	sessionCfg.ConnectionWriteTimeout = muxConnWriteTimeout
	session, err := yamux.Client(&recvStampConn{Conn: conn, m: m}, sessionCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating client: yamux: %w", err)
	}
	return session, m, nil
}

// tunnelLocalPort returns the conn's local port, the route group's source port. It is 0 for
// non-app conns, whose events then go unreported.
func tunnelLocalPort(conn net.Conn) routing.Port {
	if conn == nil {
		return 0
	}
	if a, ok := conn.LocalAddr().(appnet.Addr); ok {
		return a.Port
	}
	return 0
}

// NewClient builds a single-tunnel Client. Use AddTunnel or NewMultiClient to stripe over
// N tunnels.
func NewClient(conn net.Conn, appCl *app.Client) (*Client, error) {
	c := &Client{
		appCl:         appCl,
		closeC:        make(chan struct{}),
		keepAliveDone: make(chan struct{}),
		streams:       make(map[streamKey]streamMeta),
		// With target 1 there is no re-dial, as losing the only tunnel is left to --reconnect.
		// NewMultiClient and SetTunnelTarget raise it.
		target: 1,
		rs:     defaultRangeSplitConfig(),
		// Snapshotted before the keepalive goroutine below starts, so the loop
		// never reads the package-level vars.
		probeInterval:  livenessProbeInterval,
		hardDeadWindow: sessionHardDeadWindow,
		probeFailWin:   sessionProbeFailWindow,
	}

	session, stamp, err := newYamuxSession(conn)
	if err != nil {
		return nil, err
	}
	c.sessions = []*yamux.Session{session}
	c.recvStamp = map[*yamux.Session]*tunnelMeter{session: stamp}

	if appCl != nil {
		c.muxNote = appCl.NoteMuxEvent
		c.appSettings = appCl.AppSettings
		c.appProxyStatus = appCl.ProxyStatus
	}
	c.startMuxNotes()

	go func() {
		defer close(c.keepAliveDone)
		c.sessionKeepAliveLoop()
	}()

	return c, nil
}

// muxNoteBuffer is how many tunnel events may queue for the visor, about 2 minutes of the
// worst churn.
const muxNoteBuffer = 64

// startMuxNotes starts the goroutine that sends queued tunnel events in order, off the
// keepalive loop. It is a no-op without a reporter.
func (c *Client) startMuxNotes() {
	if c.muxNote == nil {
		return
	}
	c.muxNoteC = make(chan tunnelNote, muxNoteBuffer)
	go func() {
		for {
			select {
			case <-c.closeC:
				return
			case n := <-c.muxNoteC:
				if err := c.muxNote(n.port, n.event, n.reason, n.role); err != nil && c.appCl != nil {
					c.appCl.Log().Debugf("Reporting %s for tunnel on port %d failed: %v", n.event, n.port, err)
				}
			}
		}
	}()
}

// noteTunnel queues a tunnel event and any new role for the visor. It never blocks, and
// drops when full or with no port or reporter.
func (c *Client) noteTunnel(s *yamux.Session, event, reason, role string) {
	if s == nil {
		return
	}
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	c.sessionsMu.Unlock()
	if m == nil {
		return
	}
	c.queueTunnelNote(m.port, event, reason, role)
}

// queueTunnelNote is noteTunnel for a caller that already holds the tunnel's
// local port — the retire path, which drops the meter as it goes.
func (c *Client) queueTunnelNote(port routing.Port, event, reason, role string) {
	if c.muxNoteC == nil || port == 0 {
		return
	}
	select {
	case c.muxNoteC <- tunnelNote{port: port, event: event, reason: reason, role: role}:
	default:
	}
}

// NewMultiClient builds a Client with one tunnel per already dialed conn, ideally over
// disjoint routes.
func NewMultiClient(conns []net.Conn, appCl *app.Client) (*Client, error) {
	if len(conns) == 0 {
		return nil, errors.New("skysocks: NewMultiClient needs at least one conn")
	}
	c, err := NewClient(conns[0], appCl)
	if err != nil {
		return nil, err
	}
	for _, conn := range conns[1:] {
		if err := c.AddTunnel(conn); err != nil {
			_ = c.Close() //nolint:errcheck
			return nil, err
		}
	}
	// The app overrides this with --tunnels via SetTunnelTarget, in case some initial dials
	// failed.
	c.SetTunnelTarget(len(conns))
	return c, nil
}

// AddTunnel wraps another dialed conn in a yamux session and adds it to the tunnel set.
func (c *Client) AddTunnel(conn net.Conn) error {
	return c.addTunnel(conn, false)
}

// ErrClientClosed is returned by AddTunnel and AddStandbyTunnel after Close. The caller
// still owns the conn and must close it.
var ErrClientClosed = errors.New("skysocks: client is closed")

// addTunnel adds a session with its standby mark at once. It refuses after Close, checking
// closeC under sessionsMu so no late dial leaks a route group.
func (c *Client) addTunnel(conn net.Conn, standby bool) error {
	_, err := c.addTunnelSession(conn, standby)
	return err
}

// addTunnelSession is addTunnel returning the session it registered.
func (c *Client) addTunnelSession(conn net.Conn, standby bool) (*yamux.Session, error) {
	session, stamp, err := newYamuxSession(conn)
	if err != nil {
		return nil, err
	}
	c.sessionsMu.Lock()
	select {
	case <-c.closeC:
		c.sessionsMu.Unlock()
		_ = session.Close() //nolint:errcheck,gosec
		return nil, ErrClientClosed
	default:
	}
	c.sessions = append(c.sessions, session)
	if c.recvStamp == nil {
		c.recvStamp = make(map[*yamux.Session]*tunnelMeter)
	}
	c.recvStamp[session] = stamp
	if standby {
		if c.standby == nil {
			c.standby = make(map[*yamux.Session]bool)
		}
		c.standby[session] = true
	}
	c.sessionsMu.Unlock()
	return session, nil
}

// SetTunnelTarget sets the wanted live tunnels, to which keepalive re-dials via
// SetTunnelRedial. Values below 1 become 1, which never re-dials.
func (c *Client) SetTunnelTarget(n int) {
	if n < 1 {
		n = 1
	}
	c.redialMu.Lock()
	c.target = n
	c.redialMu.Unlock()
}

// SetRangeSplit configures HTTP range-splitting. concurrency or chunkSize below 1 keep the
// current value, and enabled=false splices everything.
func (c *Client) SetRangeSplit(enabled bool, concurrency int, chunkSize int64) {
	c.rs.enabled = enabled
	if concurrency >= 1 {
		c.rs.concurrency = concurrency
	}
	if chunkSize >= 1 {
		c.rs.chunkSize = chunkSize
	}
}

// SetRangeSplitPort sets the destination port the splitter treats as plaintext
// HTTP (default 80). Non-positive values keep the default.
func (c *Client) SetRangeSplitPort(port int) {
	if port > 0 && port <= 65535 {
		c.rs.plainPort = port
	}
}

// SetLocalResolvers installs the visor's resolving proxies so mesh names need no exit. Call
// before ListenAndServe, nil sends all to the exit.
func (c *Client) SetLocalResolvers(r *LocalResolvers) {
	c.resolvers.Store(r)
	if c.appCl != nil && r != nil {
		c.appCl.Log().Infof("Resolving %v through the visor's own proxies", r.Suffixes())
	}
}

// localResolvers is the read side of SetLocalResolvers; a nil set answers for
// nothing, so callers need no guard.
func (c *Client) localResolvers() *LocalResolvers {
	return c.resolvers.Load()
}

// SetHTTPSRangeSplitMinter turns on range splitting for :443 with a CA made once at app
// start, so that it stays the same over reconnects and can be imported beforehand.
func (c *Client) SetHTTPSRangeSplitMinter(cert *x509.Certificate, minter skynetca.LeafMinter) {
	if cert == nil || minter == nil {
		return
	}
	c.rs.caCert = cert
	c.rs.minter = minter
	c.rs.httpsEnabled = true
}

// SetHTTPSRangeSplit loads or creates the MITM root in caDir and enables :443 splitting.
// Use LoadOrCreateMITMCA and SetHTTPSRangeSplitMinter if the CA must exist first.
func (c *Client) SetHTTPSRangeSplit(caDir string) error {
	cert, minter, err := LoadOrCreateMITMCA(caDir)
	if err != nil {
		return err
	}
	c.SetHTTPSRangeSplitMinter(cert, minter)
	return nil
}

// SetHTTPSRangeSplitOriginRoots overrides the roots that verify the real origin, nil for
// system roots. It is for tests only.
func (c *Client) SetHTTPSRangeSplitOriginRoots(pool *x509.CertPool) { c.rs.originRoots = pool }

// MITMCACertPEM returns the PEM of the HTTPS range-split MITM root for the operator
// to import into a browser. ok is false when HTTPS range-splitting is not configured.
func (c *Client) MITMCACertPEM() ([]byte, bool) { return c.mitmCACertPEM() }

// SetTunnelRedial wires the app's diversify dial for replacing dead tunnels. fn returns a
// dialed conn, and nil, the default, disables re-dial.
func (c *Client) SetTunnelRedial(fn func() (net.Conn, error)) {
	c.redialMu.Lock()
	c.redial = fn
	c.redialMu.Unlock()
}

// A failed pool dial, unlike a refusal for no disjoint hop, gets bounded retries with
// growing backoff, at most 3x3 dials, staying far from the #4325 storm.
const (
	poolRetryBackoffBase = 30 * time.Second
	poolRetryBackoffMax  = 4 * time.Minute
	poolRetryRounds      = 3
)

// poolRetryDelay is the wait before failure round n (1-based): 30s, 60s, 120s,
// capped at poolRetryBackoffMax.
func poolRetryDelay(round int) time.Duration {
	ceil := setPoolRetryBackoffMax()
	d := setPoolRetryBackoffBase()
	for i := 1; i < round && d < ceil; i++ {
		d *= 2
	}
	if d > ceil {
		d = ceil
	}
	return d
}

// SetPoolDial wires the dial that grows the standby pool and must return
// router.ErrNoDisjointFirstHop rather than share a first hop. nil disables the pool.
func (c *Client) SetPoolDial(fn func() (net.Conn, error)) {
	c.redialMu.Lock()
	c.poolDial = fn
	c.redialMu.Unlock()
}

// SetStandbyPool sets the ceiling on held tunnels, active included, and arms the fill. At
// or below the active target the pool is off, and no tunnel is ever reaped.
func (c *Client) SetStandbyPool(n int) {
	c.redialMu.Lock()
	c.poolAuto = n < 0
	if n < 0 {
		n = 0
	}
	c.poolMax = n
	if c.poolCeilingLocked() > 0 {
		c.poolArmed = true
		c.poolFails = 0
		c.poolRetryRound = 0
		c.poolRetryAt = time.Time{}
	}
	c.redialMu.Unlock()
}

// StandbyPoolState reports tunnels held and in standby, whether and when the fill settled,
// and why, ceiling or no disjoint first hop.
func (c *Client) StandbyPoolState() (held, standby int, settled bool, settledAt time.Time, reason string) {
	c.sessionsMu.Lock()
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		held++
		if c.standby[s] {
			standby++
		}
	}
	c.sessionsMu.Unlock()
	c.redialMu.Lock()
	settledAt = c.poolSettledAt
	reason = c.poolSettledReason
	c.redialMu.Unlock()
	return held, standby, !settledAt.IsZero(), settledAt, reason
}

// Standby reports whether s is held in the pool rather than carrying streams.
func (c *Client) Standby(s *yamux.Session) bool {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	return c.standby[s]
}

// AddStandbyTunnel is AddTunnel for a pool tunnel, pinged like any other but not picked
// while an active tunnel is live.
func (c *Client) AddStandbyTunnel(conn net.Conn) error {
	return c.addTunnel(conn, true)
}

// activeLiveCount counts the live tunnels that are NOT in standby — the width
// the picker actually stripes streams across.
func (c *Client) activeLiveCount() int {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	n := 0
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || c.standby[s] {
			continue
		}
		n++
	}
	return n
}

// standbyRTTStale is how long a standby may be silent before its RTT ranks behind fresh
// ones. It stays eligible for failover.
const standbyRTTStale = 3 * tunnelRTTProbeInterval

// promoteBestStandby activates the lowest-RTT live standby, or returns nil. Stale and then
// benched ones rank last but stay eligible, and park holds are ignored.
func (c *Client) promoteBestStandby(reason string) *yamux.Session {
	c.sessionsMu.Lock()
	best, _ := c.bestStandbyLocked(time.Now())
	if best != nil {
		delete(c.standby, best)
		delete(c.auditions, best)
	}
	c.sessionsMu.Unlock()
	if best == nil {
		return nil
	}
	return c.notePromoted(best, reason)
}

// standbyRank is promoteBestStandby's ordering key: benched, stale, rtt —
// lower wins, in that order.
type standbyRank [3]float64

// less reports whether k ranks strictly better than o.
func (k standbyRank) less(o standbyRank) bool {
	for i := range k {
		if k[i] != o[i] {
			return k[i] < o[i]
		}
	}
	return false
}

// bestStandbyLocked is the standby promoteBestStandby would pick and its rank
// (nil when none is live). The caller holds sessionsMu.
func (c *Client) bestStandbyLocked(now time.Time) (*yamux.Session, standbyRank) {
	var (
		best  *yamux.Session
		bestK standbyRank
	)
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || !c.standby[s] {
			continue
		}
		m := c.recvStamp[s]
		k := standbyRank{0, 1, 0}
		if m != nil {
			if m.onBench(now) {
				k[0] = 1
			}
			if ms, ok := m.rtt(); ok {
				k[2] = ms
				if ns := m.stamp.Load(); ns > 0 && now.Sub(time.Unix(0, ns)) <= setStandbyRTTStale() {
					k[1] = 0
				}
			}
		}
		if best == nil || k.less(bestK) {
			best, bestK = s, k
		}
	}
	return best, bestK
}

// notePromoted publishes a promotion whose standby-map flip has already been
// made under sessionsMu, so the two promoters below report it identically.
func (c *Client) notePromoted(s *yamux.Session, reason string) *yamux.Session {
	c.noteTunnel(s, router.MuxEventTunnelPromoted, reason, TunnelRoleActive)
	if c.appCl != nil {
		c.appCl.Log().Infof("Promoted a standby tunnel into the active set (%s); %d active of %d held",
			reason, c.activeLiveCount(), c.liveSessionCount())
	}
	return s
}

// promoteFastestStandby activates a standby for a spread by capacity, measured before prior
// before neither. Benched ones are skipped, and failover uses promoteBestStandby.
func (c *Client) promoteFastestStandby(dir spreadDir, reason string) *yamux.Session {
	now := time.Now()
	c.sessionsMu.Lock()
	var (
		best     *yamux.Session
		bestTier = 3
		bestBps  float64
	)
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || !c.standby[s] {
			continue
		}
		m := c.recvStamp[s]
		if m == nil || m.onBench(now) {
			continue
		}
		bps, _, prior := m.capacityOrPrior(now, dir == spreadUp)
		if bps <= 0 {
			continue // tier 3: promoteBestStandby's RTT rank owns these
		}
		tier := 1
		if prior {
			tier = 2
		}
		if tier < bestTier || (tier == bestTier && bps > bestBps) {
			best, bestTier, bestBps = s, tier, bps
		}
	}
	if best != nil {
		delete(c.standby, best)
		delete(c.auditions, best)
	}
	c.sessionsMu.Unlock()
	if best == nil {
		return c.promoteBestStandby(reason)
	}
	return c.notePromoted(best, reason)
}

// parkTunnel moves an active tunnel to the pool and reports whether it was active. The
// caller must check it carries no streams.
func (c *Client) parkTunnel(s *yamux.Session, reason string) bool {
	if s == nil {
		return false
	}
	c.sessionsMu.Lock()
	if c.standby[s] {
		c.sessionsMu.Unlock()
		return false
	}
	if c.standby == nil {
		c.standby = make(map[*yamux.Session]bool)
	}
	c.standby[s] = true
	// Each park starts a hold (tunnelParkMinHold) against re-promotion, which failover ignores.
	if c.parkedAt == nil {
		c.parkedAt = make(map[*yamux.Session]time.Time)
	}
	c.parkedAt[s] = time.Now()
	c.sessionsMu.Unlock()
	c.noteTunnel(s, router.MuxEventTunnelParked, reason, TunnelRoleStandby)
	return true
}

// retireTunnel closes a dead tunnel, drops it from c.sessions and promotes a standby at
// once. It acts once per tunnel (the meter is the record) and does not save lone streams.
func (c *Client) retireTunnel(s *yamux.Session, reason string) bool {
	return c.retireTunnelAs(s, reason, router.MuxEventTunnelRetired, true)
}

// retireTunnelAs is retireTunnel with the ring event named and replace saying if it is a
// loss. A tunnel the router consumed as a mux leg is not (docs/design/leg-rehome.md).
func (c *Client) retireTunnelAs(s *yamux.Session, reason, event string, replace bool) bool {
	if s == nil {
		return false
	}
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	if m == nil {
		c.sessionsMu.Unlock()
		return false // already retired on an earlier tick
	}
	wasStandby := c.standby[s]
	port := m.port
	delete(c.recvStamp, s)
	delete(c.standby, s)
	for i, held := range c.sessions {
		if held == s {
			c.sessions = append(c.sessions[:i], c.sessions[i+1:]...)
			break
		}
	}
	c.sessionsMu.Unlock()

	_ = s.Close() //nolint:errcheck
	c.forgetTunnel(s)
	c.queueTunnelNote(port, event, reason, "")
	// A death re-arms the re-dial and fill here, one probe interval late, as the freed first
	// hop is not dialable at once and the refill would take a poor route.
	if replace {
		c.resetRedialBackoff()
		c.armPoolFillAfter(c.probeInterval)
	}
	// A failover takes the own standby first: it is instant, and an adoption
	// costs a round trip and a handshake. Only an empty pool waits on one.
	if !wasStandby && c.promoteBestStandby("failover: active tunnel died") == nil {
		c.maybeAdoptReserve("failover: active tunnel died")
	}
	return true
}

// armPoolFill re-opens a settled fill. Call it only on a fresh tunnel death, which frees a
// first hop, or the pool becomes a dial loop.
func (c *Client) armPoolFill() { c.armPoolFillAfter(0) }

// armPoolFillAfter arms the fill with a delay before the first dial, via poolRetryAt, so a
// freed first hop can recover. A later death restarts the window.
func (c *Client) armPoolFillAfter(delay time.Duration) {
	c.redialMu.Lock()
	if c.poolCeilingLocked() > 0 {
		c.poolArmed = true
		c.poolFails = 0
		c.poolRetryRound = 0
		c.poolRetryAt = time.Time{}
		if delay > 0 {
			c.poolRetryAt = time.Now().Add(delay)
		}
		c.poolSettledAt = time.Time{}
		c.poolSettledLogged = false
	}
	c.redialMu.Unlock()
}

// settlePool records where the fill stopped, disarms it and logs once per settle.
func (c *Client) settlePool(held int, reason string) {
	c.redialMu.Lock()
	first := !c.poolSettledLogged
	c.poolArmed = false
	c.poolSettledAt = time.Now()
	c.poolSettledN = held
	c.poolSettledReason = reason
	c.poolSettledLogged = true
	c.redialMu.Unlock()
	if first && c.appCl != nil {
		c.appCl.Log().Infof("standby pool settled at %d tunnel(s) (%s)", held, reason)
	}
}

// notePoolDialFailure books a failed pool dial. maxRedialFails in a row ends a round with a
// backoff, and after poolRetryRounds the fill rests until a death.
func (c *Client) notePoolDialFailure(err error) {
	c.redialMu.Lock()
	c.poolFails++
	fails := c.poolFails
	var wait time.Duration
	round := c.poolRetryRound
	giveUp := false
	if fails >= maxRedialFails {
		c.poolFails = 0
		c.poolRetryRound++
		round = c.poolRetryRound
		if round >= setPoolRetryRounds() {
			giveUp = true
		} else {
			wait = poolRetryDelay(round)
			c.poolRetryAt = time.Now().Add(wait)
		}
	}
	c.redialMu.Unlock()

	if giveUp {
		c.settlePool(c.liveSessionCount(), "dial failures")
		return
	}
	if c.appCl == nil {
		return
	}
	if wait > 0 {
		c.appCl.Log().Warnf("Standby pool dial failed %d times; pausing the fill for %v (round %d/%d): %v",
			maxRedialFails, wait, round, setPoolRetryRounds(), err)
		return
	}
	c.appCl.Log().Warnf("Standby pool dial failed (%d/%d): %v", fails, maxRedialFails, err)
}

// maybePoolFill dials up to setup.fill_inflight tunnels toward the ceiling. It stops at
// router.ErrNoDisjointFirstHop, bounds retries, and never removes a tunnel (#4325).
func (c *Client) maybePoolFill() {
	// A lowered ceiling is answered on the same tick a raised one is (see
	// maybePoolShrink), and before the fill reads the ceiling itself.
	c.maybePoolShrink()
	if setPoolFreeze() {
		// pool.freeze leaves the held set to the operator. A death still arms the fill, so clearing
		// the freeze refills.
		return
	}
	c.redialMu.Lock()
	fn := c.poolDial
	poolMax := c.poolCeilingLocked()
	armed := c.poolArmed
	retryAt := c.poolRetryAt
	target := c.target
	c.redialMu.Unlock()

	if fn == nil || poolMax <= 0 || !armed {
		return
	}
	// Serving out a failure round's backoff. The fill is still armed and will
	// resume on its own; this is the wait between rounds, not a rest.
	if !retryAt.IsZero() && time.Now().Before(retryAt) {
		return
	}
	held := c.liveSessionCount()
	if held <= 0 {
		// Total collapse is the app's --reconnect business, not the pool's.
		return
	}
	if held >= poolMax {
		c.settlePool(held, "pool ceiling")
		return
	}
	// Launch the dials together, up to the in-flight bound and the ceiling, so the setup dialer
	// can batch them.
	inflight := router.SetupFillInflight()
	want := min(poolMax-held, inflight)
	launched := 0
	for range want {
		if int(c.poolFillInFlight.Add(1)) > inflight {
			c.poolFillInFlight.Add(-1)
			break
		}
		launched++
	}
	if launched == 0 {
		return // every slot is busy
	}
	for i := 0; i < launched; i++ {
		go c.onePoolDial(fn, target)
	}
}

// onePoolDial makes one standby dial and records any failure, holding one of the
// setup.fill_inflight slots.
func (c *Client) onePoolDial(fn func() (net.Conn, error), target int) {
	// The slot is released however this dial ends, including the several early
	// returns below; the closure keeps that one defer next to the work.
	func() {
		defer c.poolFillInFlight.Add(-1)
		conn, err := fn()
		if err != nil {
			if app.IsNoDisjointFirstHop(err) {
				// Every route now leaves over a first hop we already hold, so this is the pool's size.
				c.settlePool(c.liveSessionCount(), "no disjoint first hop left")
				return
			}
			c.notePoolDialFailure(err)
			return
		}
		// A pool dial always lands in standby. A new route is unmeasured and proved slow when put
		// straight into the active set, so only ranked promotion adds to it.
		if aerr := c.addTunnel(conn, true); aerr != nil {
			_ = conn.Close() //nolint:errcheck,gosec
			c.notePoolDialFailure(aerr)
			return
		}
		// If the active set is still short, promote now by rank.
		if c.activeLiveCount() < target {
			c.promoteBestStandby("failover: active set short after a pool dial landed")
		}
		// Progress: the topology is answering, so the failure ledger starts over.
		c.redialMu.Lock()
		c.poolFails = 0
		c.poolRetryRound = 0
		c.poolRetryAt = time.Time{}
		c.redialMu.Unlock()
		if c.appCl != nil {
			held, standby, _, _, _ := c.StandbyPoolState()
			c.appCl.Log().Infof("Standby pool grew by one tunnel; %d held (%d standby)", held, standby)
		}
	}()
}

// liveSessionCount returns the number of tunnels still up.
func (c *Client) liveSessionCount() int {
	n := 0
	for _, s := range c.snapshotSessions() {
		if s != nil && !s.IsClosed() {
			n++
		}
	}
	return n
}

// resetRedialBackoff re-arms re-dial on a fresh tunnel death, so a backed-off exit is
// retried.
func (c *Client) resetRedialBackoff() {
	c.redialMu.Lock()
	c.redialFails = 0
	c.redialMu.Unlock()
}

// maxRedialFails bounds consecutive failed re-dials until the next tunnel death re-arms it.
const maxRedialFails = 3

// maybeRedial dials one diversified replacement when active tunnels are below target, one
// at a time with backoff. It never acts when all are closed, left to --reconnect.
func (c *Client) maybeRedial(live int) {
	c.redialMu.Lock()
	fn := c.redial
	target := max(c.target, 1)
	backedOff := c.redialFails >= maxRedialFails
	c.redialMu.Unlock()

	if fn == nil || backedOff || c.activeLiveCount() >= target || live <= 0 || c.adoptInFlight.Load() {
		return
	}
	if !c.redialInFlight.CompareAndSwap(false, true) {
		return // a re-dial is already running
	}
	go func() {
		defer c.redialInFlight.Store(false)
		// A leg reserve is a tunnel that needs no route setup.
		if c.adoptReserve("re-dial: active set short") {
			c.resetRedialBackoff()
			return
		}
		conn, err := fn()
		if err != nil {
			c.redialMu.Lock()
			c.redialFails++
			fails := c.redialFails
			c.redialMu.Unlock()
			if c.appCl != nil {
				if fails >= maxRedialFails {
					c.appCl.Log().Warnf("Tunnel re-dial failed (%d/%d consecutive); backing off until the next tunnel death: %v", fails, maxRedialFails, err)
				} else {
					c.appCl.Log().Warnf("Tunnel re-dial failed (%d/%d); retrying next tick: %v", fails, maxRedialFails, err)
				}
			}
			return
		}
		if aerr := c.AddTunnel(conn); aerr != nil {
			_ = conn.Close() //nolint:errcheck,gosec
			c.redialMu.Lock()
			c.redialFails++
			c.redialMu.Unlock()
			if c.appCl != nil {
				c.appCl.Log().Warnf("Tunnel re-dial connected but wrapping it failed: %v", aerr)
			}
			return
		}
		c.redialMu.Lock()
		c.redialFails = 0
		c.redialMu.Unlock()
		if c.appCl != nil {
			c.appCl.Log().Infof("Re-dialed a replacement tunnel; %d live tunnel(s) toward target %d", c.liveSessionCount(), target)
		}
	}()
}

// lastRecvTime returns when bytes were last read from s's conn, or zero. Keepalive uses it
// as liveness evidence besides pongs.
func (c *Client) lastRecvTime(s *yamux.Session) time.Time {
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	c.sessionsMu.Unlock()
	if m == nil {
		return time.Time{}
	}
	if ns := m.stamp.Load(); ns > 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// recordTunnelRTT folds a yamux ping round-trip into the tunnel's RTT
// estimate, which is what pickSessionFor(pickAny) sorts on.
func (c *Client) recordTunnelRTT(s *yamux.Session, rtt time.Duration) {
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	c.sessionsMu.Unlock()
	if m != nil {
		m.recordRTT(rtt)
	}
}

func (c *Client) snapshotSessions() []*yamux.Session {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	out := make([]*yamux.Session, len(c.sessions))
	copy(out, c.sessions)
	return out
}

// leastLoaded returns the index of the smallest non-negative count, lowest on ties, or -1.
// Closed or skipped tunnels are negative.
func leastLoaded(counts []int) int {
	best := -1
	for i, n := range counts {
		if n < 0 {
			continue
		}
		if best == -1 || n < counts[best] {
			best = i
		}
	}
	return best
}

// pickSession returns the tunnel for a lone stream, such as a browser connection or upload,
// or nil when every tunnel is closed.
func (c *Client) pickSession() *yamux.Session {
	return c.pickSessionFor(pickAny)
}

// pickSessionFor picks lone streams by lowest rtt x (streams+1) and range chunks by least
// (streams+1)/capacity, skipping benched tunnels unless alone. It takes no auditions.
func (c *Client) pickSessionFor(dir pickDir) *yamux.Session {
	return c.pickSessionKind(dir, pickLone)
}

// pickSessionKind is pickSessionFor with the kind given. Only a sibling chunk stream may
// use a standby's audition offer.
func (c *Client) pickSessionKind(dir pickDir, kind pickKind) *yamux.Session {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	if len(c.sessions) == 0 {
		return nil
	}
	now := time.Now()
	counts := make([]int, len(c.sessions))
	caps := make([]float64, len(c.sessions))
	fresh := make([]bool, len(c.sessions))
	rtts := make([]float64, len(c.sessions))
	rttOK := make([]bool, len(c.sessions))
	best := 0.0
	anyBusy := false
	// Benched and standby tunnels are skipped unless no other live one exists. The exception is
	// an audition, which only a sibling chunk stream may take.
	var auditioning *yamux.Session
	if kind == pickSibling {
		auditioning = c.auditionPickLocked(now)
	}
	sitOut := make([]bool, len(c.sessions))
	spare := 0
	for i, s := range c.sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		if c.standby[s] && s != auditioning {
			sitOut[i] = true
			continue
		}
		// Snubbed tunnels sit out too, or stale-idle credit would return chunks to them. A probing
		// one sits out once it holds its chunk.
		if m := c.recvStamp[s]; m != nil && (m.onBench(now) || m.snubSitOut()) {
			sitOut[i] = true
			continue
		}
		spare++
	}
	// An audition overrides the RTT rule, which would pick the active tunnel again.
	if auditioning != nil && !auditioning.IsClosed() {
		if m := c.recvStamp[auditioning]; m != nil {
			m.sample(now, false) // start its sample window at the stream, not before
		}
		return auditioning
	}
	for i, s := range c.sessions {
		if s == nil || s.IsClosed() || (sitOut[i] && spare > 0) {
			counts[i] = -1
			continue
		}
		counts[i] = s.NumStreams()
		anyBusy = anyBusy || counts[i] > 0
		if m := c.recvStamp[s]; m != nil {
			m.sample(now, counts[i] > 0)
			caps[i], fresh[i] = m.capacityDir(now, dir.up())
			if caps[i] > best {
				best = caps[i]
			}
			rtts[i], rttOK[i] = m.rtt()
		}
	}
	if dir == pickAny {
		// Lowest rtt x (streams+1) wins, unmeasured last, ties to fewer streams. Without any ping,
		// leastLoaded decides.
		idx := -1
		bestRTT := 0.0
		for i, n := range counts {
			if n < 0 || !rttOK[i] {
				continue
			}
			score := rtts[i] * float64(n+1)
			if idx == -1 || score < bestRTT || (score == bestRTT && n < counts[idx]) {
				idx, bestRTT = i, score
			}
		}
		if idx >= 0 {
			return c.sessions[idx]
		}
		if idx = leastLoaded(counts); idx < 0 {
			return nil
		}
		return c.sessions[idx]
	}
	idx := leastLoaded(counts)
	if idx < 0 || best <= 0 {
		if idx < 0 {
			return nil
		}
		return c.sessions[idx]
	}
	// Unproven or stale tunnels get the best capacity for range chunks, so they are probed.
	// Upload chunks use the median, as a burst cannot hide one slow chunk.
	credit := best
	if dir.up() {
		if med := medianMeasured(caps); med > 0 {
			credit = med
		}
	}
	idx = -1
	bestScore, bestRTT := 0.0, 0.0
	for i, n := range counts {
		if n < 0 {
			continue
		}
		cp := caps[i]
		if cp <= 0 || (n == 0 && !fresh[i] && anyBusy) {
			cp = credit
		}
		rttMs := 0.0
		if rttOK[i] {
			rttMs = rtts[i]
		}
		score := float64(n+1) / cp
		// For uploads only, lower RTT breaks capacity ties. Downloads still tie on stream count.
		switch {
		case idx == -1 || score < bestScore:
		case score != bestScore:
			continue
		case dir.up() && rttBeats(rttMs, bestRTT):
		case dir.up() && rttMs != bestRTT:
			continue
		case n < counts[idx]:
		default:
			continue
		}
		idx, bestScore, bestRTT = i, score, rttMs
	}
	return c.sessions[idx]
}

// rttBeats reports whether ms displaces bestMs. An unmeasured RTT (0) never displaces or
// stands in for a measured one.
func rttBeats(ms, bestMs float64) bool {
	if ms <= 0 {
		return false
	}
	return bestMs <= 0 || ms < bestMs
}

// anySessionLive reports whether at least one tunnel is still up. With a single
// tunnel this is exactly !session.IsClosed().
func (c *Client) anySessionLive() bool {
	for _, s := range c.snapshotSessions() {
		if s != nil && !s.IsClosed() {
			return true
		}
	}
	return false
}

// allSessionsClosed reports whether every tunnel is closed (the whole-client
// teardown / reconnect trigger). An empty set counts as closed.
func (c *Client) allSessionsClosed() bool {
	return !c.anySessionLive()
}

// totalStreams sums the open stream counts across live tunnels — the aggregate
// "N open stream(s)" the status page reports.
func (c *Client) totalStreams() int {
	total := 0
	for _, s := range c.snapshotSessions() {
		if s != nil && !s.IsClosed() {
			total += s.NumStreams()
		}
	}
	return total
}

// tunnelStreamCounts returns open streams per tunnel local port, the visor's name for it.
// Sessions with port 0 are skipped since they would collide.
func (c *Client) tunnelStreamCounts() map[routing.Port]int {
	sessions := c.snapshotSessions()
	if len(sessions) == 0 {
		return nil
	}
	out := make(map[routing.Port]int, len(sessions))
	for _, s := range sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		c.sessionsMu.Lock()
		m := c.recvStamp[s]
		c.sessionsMu.Unlock()
		if m == nil || m.port == 0 {
			continue
		}
		out[m.port] = s.NumStreams()
	}
	return out
}

// ListenAndServe start tcp listener on addr and proxies incoming
// connection to a remote proxy server.
func (c *Client) ListenAndServe(addr string) error {
	l, err := ReuseListen(addr)
	if err != nil {
		if c.appCl != nil {
			c.setAppError(err)
		}
		return fmt.Errorf("listen: %w", err)
	}

	if c.appCl != nil {
		c.appCl.Log().Infof("Listening skysocks client on %s", addr)
	}
	return c.Serve(l)
}

// Serve proxies the connections l accepts until the client closes, as
// ListenAndServe does on a listener it makes itself.
func (c *Client) Serve(l net.Listener) error {
	c.listener = l
	go func() {
		<-c.closeC
		l.Close() //nolint:errcheck,gosec
	}()

	for {
		conn, err := l.Accept()
		if err != nil {
			select {
			case <-c.closeC:
				// Close ended the listener and is still tearing the tunnels
				// down. Calling it again would only wait for that.
				return fmt.Errorf("accept: %w", err)
			default:
			}
			if c.appCl != nil {
				c.appCl.Log().Errorf("Error accepting: %v", err)
			}
			// Close the session on Accept failure too, or it leaks. close() is once-only.
			c.close()
			return fmt.Errorf("accept: %w", err)
		}

		if c.appCl != nil {
			c.appCl.Log().Debug("Accepted skysocks client")
		}
		c.accept.accepted.Add(1)

		// Each connection gets its own goroutine and the tunnel is picked after the target is
		// known, so a slow open does not block the accept loop.
		go c.serveBrowserConn(conn)
	}
}

// serveBrowserConn owns one browser connection. It reads the target before dialing, so
// status.skysocks and mesh names work without an exit.
func (c *Client) serveBrowserConn(conn net.Conn) {
	br, ok := readBrowserRequest(conn, false)
	if !ok {
		conn.Close() //nolint:errcheck,gosec
		return
	}

	// Requests with no usable target (exit-driven handshake, unparsed address type, UDP
	// ASSOCIATE) go straight to the exit.
	if br.needsExit() {
		c.serveViaExit(conn, br)
		return
	}

	// Reserved status host: in-process, no exit stream, no resolver.
	if br.isStatusSurface() {
		c.serveStatusPage(conn, nil)
		conn.Close() //nolint:errcheck,gosec
		return
	}

	// A mesh name belongs to the visor's resolving proxy, which is reachable
	// whether or not this client has a tunnel.
	if port, found := c.localResolvers().PortFor(br.host); found {
		c.serveViaLocalResolver(conn, br, port)
		return
	}

	c.serveViaExit(conn, br)
}

// serveViaExit picks a tunnel, opens a stream, replays the handshake and splices. The
// client is torn down only when every tunnel is closed.
func (c *Client) serveViaExit(conn net.Conn, br browserRequest) {
	// pickSession is nil only when every tunnel is closed, and a sentinel error then takes the
	// failed-open path.
	sess := c.pickSession()
	if sess == nil {
		c.accept.pickNil.Add(1)
		c.serveRouteDown(conn, br, errAllTunnelsDown)
		return
	}

	start := time.Now()
	stream, err := sess.Open()
	c.accept.observeOpen(time.Since(start), err)
	if err != nil {
		c.serveRouteDown(conn, br, err)
		return
	}

	if c.appCl != nil {
		c.appCl.Log().Debug("Opened session skysocks client")
	}
	c.handleStream(conn, stream, br)
}

// serveRouteDown serves a plaintext HTTP interstitial that retries, keeping
// status.skysocks reachable. It closes the client only if every tunnel is closed.
func (c *Client) serveRouteDown(conn net.Conn, br browserRequest, cause error) {
	// The interstitial is a short fixed exchange; bound it so a stalled browser
	// cannot pin this goroutine. The conn is closed below either way.
	_ = conn.SetDeadline(time.Now().Add(interstitialWriteWindow)) //nolint:errcheck
	reachable := c.anySessionLive()
	if serr := proxyinterstitial.ServeSOCKS5Parsed(conn, br.host, br.port,
		proxyinterstitial.StatusLine(cause), "skysocks", c.statusOverride, c.exitReachable); serr != nil && c.appCl != nil {
		c.appCl.Log().Debugf("route-down interstitial not served: %v", serr)
	}
	conn.Close() //nolint:errcheck,gosec
	if reachable {
		if c.appCl != nil {
			c.appCl.Log().Debugf("no exit stream for this connection but a tunnel is up; keeping listener: %v", cause)
		}
		return
	}
	c.close()
}

// serveViaLocalResolver splices a mesh name to the resolving proxy. A dial failure gets the
// interstitial, not the exit, which cannot reach .skynet.
func (c *Client) serveViaLocalResolver(conn net.Conn, br browserRequest, port routing.Port) {
	rc, err := c.localResolvers().Open(port, br.greeting, br.req)
	if err != nil {
		if c.appCl != nil {
			c.appCl.Log().Debugf("local resolver on port %d did not answer for %s: %v", port, br.host, err)
		}
		_ = conn.SetDeadline(time.Now().Add(interstitialWriteWindow)) //nolint:errcheck
		if serr := proxyinterstitial.ServeSOCKS5Parsed(conn, br.host, br.port,
			proxyinterstitial.StatusLine(err), "skysocks", c.statusOverride, nil); serr != nil && c.appCl != nil {
			c.appCl.Log().Debugf("resolver-down interstitial not served: %v", serr)
		}
		conn.Close() //nolint:errcheck,gosec
		return
	}
	if c.appCl != nil {
		c.appCl.Log().Debugf("Serving %s through the visor's resolving proxy on port %d", br.host, port)
	}
	clearDeadlines(conn, rc)
	c.splicePrefixed(conn, rc, nil)
}

// livenessProbeInterval is the default ping interval, as a torn down route group may never
// give EOF. NewClient snapshots it, and tests may set it first.
var livenessProbeInterval = 15 * time.Second

// tunnelRTTProbeInterval is how often each tunnel's RTT is measured, which steers every
// lone stream.
const tunnelRTTProbeInterval = 5 * time.Second

// sessionHardDeadWindow is the silence, with no pong or bytes, before retiring a tunnel. It
// is long because a reorder wedge can block pongs on a live tunnel.
var sessionHardDeadWindow = 45 * time.Second

// sessionKeepAliveLoop pings each tunnel, one at a time, counting late pongs, retires dead
// ones and re-dials. The client closes only when every tunnel is closed.
func (c *Client) sessionKeepAliveLoop() {
	ticker := time.NewTicker(c.probeInterval)
	defer ticker.Stop()

	// The RTT probe for lone-stream picks runs on this loop on its own cadence.
	rttTicker := time.NewTicker(setTunnelRTTProbeInterval())
	defer rttTicker.Stop()
	rttInFlight := make(map[*yamux.Session]bool)
	rttDoneC := make(chan *yamux.Session, 64)

	// The ticker only paces the pool fill, which is a no-op unless armed.
	poolTicker := time.NewTicker(setPoolFillInterval())
	defer poolTicker.Stop()

	// The promoter runs at the RTT refresh cadence and is inert without a pool.
	promoteTicker := time.NewTicker(setTunnelPromoteInterval())
	defer promoteTicker.Stop()

	// The snub check runs at half the bound, so a tunnel crosses it within one tick.
	snubTicker := time.NewTicker(snubTick())
	defer snubTicker.Stop()

	type probeResult struct {
		s   *yamux.Session
		ok  bool
		rtt time.Duration
	}
	// resC carries ping results, even late ones, and is buffered so no ping goroutine blocks.
	resC := make(chan probeResult, 64)
	lastPong := make(map[*yamux.Session]time.Time) // last time a pong was seen (early or late)
	inFlight := make(map[*yamux.Session]bool)      // a ping is outstanding for this session
	// probes records what each tunnel's pings DID, which is the evidence a
	// retire now needs on top of the silence (tunnel_liveness.go).
	probes := newProbeLedger()
	prevLive := -1

	for {
		select {
		case <-c.closeC:
			return
		case r := <-resC:
			// A late pong still counts, so a tunnel whose wedge clears is not retired.
			if _, known := lastPong[r.s]; !known {
				continue // retired while the ping was out
			}
			delete(inFlight, r.s)
			probes.result(r.s, r.ok)
			if r.ok {
				lastPong[r.s] = time.Now()
				c.recordTunnelRTT(r.s, r.rtt)
			}
		case <-rttTicker.C:
			// The app is the RPC client, so live knob changes must be pulled here, and may re-cadence
			// the tickers.
			if c.pullSettings() {
				rttTicker.Reset(setTunnelRTTProbeInterval())
				poolTicker.Reset(setPoolFillInterval())
				promoteTicker.Reset(setTunnelPromoteInterval())
				snubTicker.Reset(snubTick())
				ticker.Reset(c.livenessInterval())
			}
			// Capacity priors are pulled more slowly, since only the visor knows what an idle standby's
			// transports can carry.
			c.pullCapacityPriors(time.Now())
			// ...and the published-resolver lookup, which only runs while this
			// client has none (see pullLocalResolvers).
			c.pullLocalResolvers(time.Now())
			// Refresh every live tunnel's RTT, at most one probe outstanding per
			// tunnel: a ping wedged behind a reorder gap must not pile up.
			for _, s := range c.snapshotSessions() {
				if s.IsClosed() {
					// Retire on this tick, since waiting for the 15 s liveness ticker delays failover.
					c.retireTunnel(s, "tunnel session closed")
					delete(rttInFlight, s)
					continue
				}
				if rttInFlight[s] {
					continue
				}
				rttInFlight[s] = true
				go func(s *yamux.Session) {
					rtt, err := s.Ping()
					if err == nil {
						c.recordTunnelRTT(s, rtt)
					}
					select {
					case rttDoneC <- s:
					case <-c.closeC:
					}
				}(s)
			}
		case s := <-rttDoneC:
			delete(rttInFlight, s)
		case <-poolTicker.C:
			c.maybePoolFill()
		case <-promoteTicker.C:
			c.maybePromote()
			// Retry mux.shape each tick, as a tunnel to park may carry streams for minutes. It is inert
			// under mux.shape=auto.
			c.reconcileShape()
		case <-snubTicker.C:
			c.evaluateSnubs(time.Now())
		case <-ticker.C:
			now := time.Now()
			for _, s := range c.snapshotSessions() {
				if s.IsClosed() {
					// A tunnel that closed on its own is also an active death, with the same once-only
					// failover.
					c.retireTunnel(s, "tunnel session closed")
					delete(lastPong, s)
					delete(inFlight, s)
					probes.forget(s)
					continue
				}
				if _, seen := lastPong[s]; !seen {
					lastPong[s] = now // seed on first sight so a never-ponging conn still ages out
				}
				// Only one ping is outstanding per tunnel, so wedged pings do not pile up.
				if !inFlight[s] {
					inFlight[s] = true
					probes.sent(s, now)
					go func(s *yamux.Session) {
						rtt, err := s.Ping()
						select {
						case resC <- probeResult{s: s, ok: err == nil, rtt: rtt}:
						case <-c.closeC:
						}
					}(s)
				}
				// Retire only after no pong and no bytes for the whole window, as bulk transfers delay
				// pongs.
				lastAlive := lastPong[s]
				if rt := c.lastRecvTime(s); rt.After(lastAlive) {
					lastAlive = rt
				}
				// A probe must also have failed, since a local dataplane stall looks like silence too. See
				// tunnel_liveness.go.
				if now.Sub(lastAlive) >= c.hardDeadWindow &&
					probes.failed(s, inFlight[s], now, c.probeFailWindow()) {
					silent := now.Sub(lastAlive).Truncate(time.Second)
					if c.appCl != nil {
						c.appCl.Log().Warnf("Liveness probe failed and no traffic either way for %v (> hard-dead window); tunnel gone, retiring it", silent)
					}
					// This also promotes the best standby at once if the tunnel was active.
					c.retireTunnel(s, fmt.Sprintf("liveness: probe failed and no bytes for %v", silent))
					delete(lastPong, s)
					delete(inFlight, s)
					probes.forget(s)
				}
			}
			current := c.snapshotSessions()
			for s := range lastPong {
				if !slices.Contains(current, s) {
					delete(lastPong, s)
					delete(inFlight, s)
					probes.forget(s)
				}
			}
			if c.allSessionsClosed() {
				c.close()

				return
			}
			// Backstop for a tunnel that left without a retire. It is sampled every 15 s, so
			// retireTunnel is the real trigger.
			live := c.liveSessionCount()
			if prevLive >= 0 && live < prevLive {
				c.resetRedialBackoff()
				c.armPoolFill()
			}
			prevLive = live
			c.maybeRedial(live)
		}
	}
}

// sessionPingAlive reports whether a ping returns within timeout. The ping runs in a
// goroutine so a wedged one cannot stall the caller.
func sessionPingAlive(s *yamux.Session, timeout time.Duration) bool {
	done := make(chan error, 1)
	go func() {
		_, err := s.Ping()
		done <- err
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(timeout):
		return false
	}
}

// sessionAlive reports whether any tunnel answers a ping within timeout.
func (c *Client) sessionAlive(timeout time.Duration) bool {
	for _, s := range c.snapshotSessions() {
		if s != nil && sessionPingAlive(s, timeout) {
			return true
		}
	}
	return false
}

// handleStream serves an exit request on a new stream after the browser handshake is read,
// replaying it byte for byte.
func (c *Client) handleStream(conn, stream net.Conn, br browserRequest) {
	opened, proceed, target := c.openExitFor(conn, stream, br)
	if !proceed {
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		if c.allSessionsClosed() {
			c.close()
		}
		return
	}

	stream = opened

	// Track the stream for the status page. Wrapping the stream in countingConn meters both the
	// splice and range-split paths.
	if id, ok := streamID(stream); ok {
		key := streamKey{tunnel: sessionOf(stream), id: id}
		up, down := c.addStream(key, target)
		stream = &countingConn{Conn: stream, rd: down, wr: up}
		defer c.removeStream(key)
	}

	// Plain HTTP GETs are range-split over tunnels. serveHTTPRangeSplit owns both ends and
	// splices what it cannot split, and all else is spliced.
	if c.rs.enabled && c.isPlainPort(target) {
		c.serveHTTPRangeSplit(conn, stream)
	} else if c.rs.httpsEnabled && c.rs.minter != nil && isPort443(target) {
		// Opt-in TLS-terminating split (rangesplit_https.go). Only reached when the
		// operator enabled it and a minter exists; a plain :443 splices as before.
		c.serveHTTPSRangeSplit(conn, stream, target)
	} else {
		if isPort443(target) {
			stream = c.firstByteWatch(stream)
		}
		c.splicePrefixed(conn, stream, nil)
	}

	if c.allSessionsClosed() {
		c.close()
	}
}

// interstitialWriteWindow bounds the short fixed exchange that serves a
// route-down or resolver-down interstitial to the browser.
const interstitialWriteWindow = 5 * time.Second

// statusSniffTimeout bounds the SOCKS5 handshake read so a bad client cannot pin a
// goroutine. It is cleared before the splice.
const statusSniffTimeout = 15 * time.Second

// browserRequest is a SOCKS5 request with no-auth answered locally and nothing dialed.
// greeting and req are kept verbatim for whoever serves it.
type browserRequest struct {
	greeting []byte
	req      []byte
	host     string
	port     int
	// authForward marks a browser that offered no no-auth method, so only the exit can drive
	// the handshake and no target is known.
	authForward bool
	// unknownATYP marks an address type this client does not parse. The target is
	// unknown, so the exit gets what was read and deals with the rest.
	unknownATYP bool
	// udpAssociate marks CMD=UDP ASSOCIATE, whose address is the datagram source, not a
	// destination. It goes to an exit stream (udp.go).
	udpAssociate bool
}

// target is the "host:port" the request names, for the status page's per-stream
// detail. Empty when no target could be parsed.
func (br browserRequest) target() string {
	if br.host == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d", br.host, br.port)
}

// needsExit reports a request whose target this client cannot act on itself.
func (br browserRequest) needsExit() bool {
	return br.authForward || br.unknownATYP || br.udpAssociate
}

// isStatusSurface reports the reserved status.skysocks host, which this client
// answers in-process.
func (br browserRequest) isStatusSurface() bool {
	surface, ok := proxystatus.Match(br.host)
	return ok && surface == proxystatus.SurfaceSkysocks
}

// readBrowserRequest reads the handshake and CONNECT, answering no-auth locally.
// forceNoAuth does so even if not offered, and false means close the conn.
func readBrowserRequest(conn net.Conn, forceNoAuth bool) (browserRequest, bool) {
	// Only the browser side gets a read deadline: nothing else has been touched
	// yet, which is the whole point of reading the target first.
	_ = conn.SetReadDeadline(time.Now().Add(statusSniffTimeout)) //nolint:errcheck

	// Greeting: VER, NMETHODS, METHODS[NMETHODS]. Buffered so it can be replayed
	// byte-for-byte to whoever serves the request.
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(conn, hdr); err != nil || hdr[0] != 0x05 {
		return browserRequest{}, false
	}
	br := browserRequest{greeting: make([]byte, 2+int(hdr[1]))}
	br.greeting[0], br.greeting[1] = hdr[0], hdr[1]
	if _, err := io.ReadFull(conn, br.greeting[2:]); err != nil {
		return browserRequest{}, false
	}

	// If the browser did not offer no-auth we can't answer locally; the exit
	// drives the negotiation and everything rides through.
	if !forceNoAuth && !offersNoAuth(br.greeting) {
		br.authForward = true
		return br, true
	}
	// Answer method-selection to the browser ourselves (no-auth) so the CONNECT
	// target can be read WITHOUT contacting anything.
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return browserRequest{}, false
	}

	// CONNECT request: VER, CMD, RSV, ATYP, ADDR, PORT. Buffered for the same
	// replay as the greeting.
	rhdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, rhdr); err != nil || rhdr[0] != 0x05 {
		return browserRequest{}, false
	}
	br.req = append([]byte{}, rhdr...)
	switch rhdr[3] {
	case 0x01: // IPv4
		b := make([]byte, 4)
		if _, err := io.ReadFull(conn, b); err != nil {
			return browserRequest{}, false
		}
		br.host = net.IP(b).String()
		br.req = append(br.req, b...)
	case 0x03: // domain
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return browserRequest{}, false
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(conn, b); err != nil {
			return browserRequest{}, false
		}
		br.host = string(b)
		br.req = append(br.req, l[0])
		br.req = append(br.req, b...)
	case 0x04: // IPv6
		b := make([]byte, 16)
		if _, err := io.ReadFull(conn, b); err != nil {
			return browserRequest{}, false
		}
		br.host = net.IP(b).String()
		br.req = append(br.req, b...)
	default:
		// The port is deliberately left unread: the exit receives what was read
		// and consumes the rest off the splice.
		br.unknownATYP = true
		return br, true
	}

	portB := make([]byte, 2)
	if _, err := io.ReadFull(conn, portB); err != nil {
		return browserRequest{}, false
	}
	br.req = append(br.req, portB...)
	br.port = int(portB[0])<<8 | int(portB[1])
	br.udpAssociate = rhdr[1] == cmdUDPAssociate

	return br, true
}

// openExitFor completes br and reports whether to splice opened, which is stream or one on
// another tunnel. target is the CONNECT host:port, or "" if none was parsed.
func (c *Client) openExitFor(conn, stream net.Conn, br browserRequest) (opened net.Conn, proceed bool, target string) {
	switch {
	case br.authForward:
		return stream, c.forwardExitHandshake(conn, stream, br.greeting), ""
	case br.unknownATYP:
		if err := c.openExit(stream, br.greeting); err != nil {
			return stream, false, ""
		}
		if _, err := stream.Write(br.req); err != nil {
			return stream, false, ""
		}
		clearDeadlines(conn, stream)
		return stream, true, ""
	case br.udpAssociate:
		clearDeadlines(conn, stream)
		c.serveUDPAssociate(conn, stream)
		return stream, false, ""
	}

	// The CONNECT is pipelined behind the greeting, which saves a round trip.
	opened, err := c.openExitHedged(stream, br)
	if err != nil {
		return stream, false, ""
	}
	clearDeadlines(conn, opened)
	return opened, true, br.target()
}

// offersNoAuth reports whether a SOCKS5 greeting advertises no-auth (0x00).
func offersNoAuth(greeting []byte) bool {
	if len(greeting) < 2 {
		return false
	}
	return bytes.IndexByte(greeting[2:], 0x00) >= 0
}

// openExit does the exit's SOCKS5 method exchange under a read deadline. A timeout is
// logged, counted and benches the tunnel.
func (c *Client) openExit(stream net.Conn, greeting []byte) error {
	return c.openExitPipelined(stream, greeting, nil)
}

// openExitPipelined is openExit with the CONNECT written in the same write as the greeting,
// saving a round trip. Failures are handled the same.
func (c *Client) openExitPipelined(stream net.Conn, greeting, pipelined []byte) error {
	started := time.Now()
	_ = stream.SetReadDeadline(started.Add(c.exitOpenWindow(stream))) //nolint:errcheck
	head := greeting
	if len(pipelined) > 0 {
		head = make([]byte, 0, len(greeting)+len(pipelined))
		head = append(head, greeting...)
		head = append(head, pipelined...)
	}
	if _, err := stream.Write(head); err != nil {
		return err
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(stream, method); err != nil {
		if isTimeout(err) {
			c.noteExitOpenTimeout(stream, time.Since(started), err)
		}
		return err
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		return fmt.Errorf("exit selected non-no-auth method %v", method)
	}
	// The exit answered: whatever benched this tunnel is over.
	if m, _ := c.tunnelOf(stream); m != nil {
		m.unbench()
	}
	return nil
}

// exitOpenRTTFactor is the default of tunnel.exit_open_rtt_factor.
const exitOpenRTTFactor = 4

// exitOpenWindow is the reply wait, tunnel.exit_open_timeout (or the test override), at
// least tunnel.exit_open_rtt_factor times the RTT.
func (c *Client) exitOpenWindow(stream net.Conn) time.Duration {
	win := setExitOpenTimeout()
	if c.sniffTimeout > 0 {
		win = c.sniffTimeout
	}
	if m, _ := c.tunnelOf(stream); m != nil {
		if rtt, ok := m.rtt(); ok {
			floor := time.Duration(float64(setExitOpenRTTFactor()) * rtt * float64(time.Millisecond))
			if floor > win {
				win = floor
			}
		}
	}
	return win
}

// isTimeout reports whether err is a deadline expiry, from yamux ErrTimeout or
// os.ErrDeadlineExceeded.
func isTimeout(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// tunnelOf returns the stream's tunnel meter and index, or (nil, -1) for streams not from
// our sessions.
func (c *Client) tunnelOf(stream net.Conn) (*tunnelMeter, int) {
	sr, ok := stream.(interface{ Session() *yamux.Session })
	if !ok {
		return nil, -1
	}
	sess := sr.Session()
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	for i, s := range c.sessions {
		if s == sess {
			return c.recvStamp[s], i
		}
	}
	return nil, -1
}

// noteExitOpenTimeout logs a WARN, counts the timeout and benches the tunnel.
func (c *Client) noteExitOpenTimeout(stream net.Conn, elapsed time.Duration, err error) {
	c.exitOpenTimeouts.Add(1)
	m, idx := c.tunnelOf(stream)
	if m != nil {
		m.bench(time.Now())
	}
	if c.appCl == nil {
		return
	}
	tunnel := "tunnel ?"
	if idx >= 0 {
		tunnel = fmt.Sprintf("tunnel %d/%d", idx+1, len(c.snapshotSessions()))
	}
	c.appCl.Log().Warnf("Exit never answered the SOCKS5 greeting on %s after %s (%v); benching it for %s — %d exit-open timeout(s) so far",
		tunnel, elapsed.Round(100*time.Millisecond), err, setExitOpenPenalty(), c.exitOpenTimeouts.Load())
}

// forwardExitHandshake relays the handshake to the exit and splices, for a browser with no
// no-auth method. Such a client never uses status.skysocks.
func (c *Client) forwardExitHandshake(conn, stream net.Conn, greeting []byte) bool {
	_ = stream.SetReadDeadline(time.Now().Add(c.exitOpenWindow(stream))) //nolint:errcheck
	if _, err := stream.Write(greeting); err != nil {
		return false
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(stream, method); err != nil {
		return false
	}
	if _, err := conn.Write(method); err != nil {
		return false
	}
	clearDeadlines(conn, stream)
	return true
}

// streamID returns the yamux stream id, or ok=false for another conn type, which then is
// not tracked.
func streamID(stream net.Conn) (uint32, bool) {
	if s, ok := stream.(interface{ StreamID() uint32 }); ok {
		return s.StreamID(), true
	}
	return 0, false
}

// rateSampleMin is the shortest interval between rate samples. Below it the last smoothed
// rate is kept.
const rateSampleMin = 400 * time.Millisecond

// rateEWMAAlpha is the weight of the newest rate sample in the smoothed rate.
const rateEWMAAlpha = 0.5

// representativeRouteRTT returns the lowest route RTT among alive legs, else first-hop RTT,
// else 0. yamux exposes no per-stream RTT.
func representativeRouteRTT(legs []proxystatus.Leg) float64 {
	best := 0.0
	for _, l := range legs {
		if !l.Alive {
			continue
		}
		cand := l.RouteLatencyMS
		if cand <= 0 {
			cand = l.LatencyMS
		}
		if cand <= 0 {
			continue
		}
		if best == 0 || cand < best {
			best = cand
		}
	}
	return best
}

// addStream, removeStream and streamSnapshot keep the open-stream registry. addStream
// returns the counters to wire into a countingConn.
func (c *Client) addStream(key streamKey, target string) (up, down *atomic.Uint64) {
	up, down = new(atomic.Uint64), new(atomic.Uint64)
	now := time.Now()
	c.streamsMu.Lock()
	if c.streams == nil {
		c.streams = make(map[streamKey]streamMeta)
	}
	c.streams[key] = streamMeta{target: target, since: now, sent: up, recv: down, lastSample: now}
	c.streamsMu.Unlock()
	return up, down
}

func (c *Client) removeStream(key streamKey) {
	c.streamsMu.Lock()
	delete(c.streams, key)
	c.streamsMu.Unlock()
}

// rangeSplitSnapshot returns the range-split summary, or nil when disabled, so zero totals
// mean enabled but idle.
func (c *Client) rangeSplitSnapshot() *proxystatus.RangeSplit {
	if !c.rs.enabled {
		return nil
	}
	return &proxystatus.RangeSplit{
		Enabled:         true,
		ActiveSplits:    c.rsActive.Load(),
		TotalSplits:     c.rsSplits.Load(),
		TotalChunks:     c.rsChunks.Load(),
		TotalBytes:      c.rsBytes.Load(),
		StreamsPerSplit: c.rsConcurrency(),
		ChunkSize:       c.rsChunkSize(),
	}
}

// streamSnapshot returns open streams sorted by id with bytes and smoothed rates, updated
// under streamsMu at most every rateSampleMin.
func (c *Client) streamSnapshot() []proxystatus.Stream {
	c.streamsMu.Lock()
	defer c.streamsMu.Unlock()
	if len(c.streams) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]proxystatus.Stream, 0, len(c.streams))
	for key, m := range c.streams {
		var curSent, curRecv uint64
		if m.sent != nil {
			curSent = m.sent.Load()
		}
		if m.recv != nil {
			curRecv = m.recv.Load()
		}
		if dt := now.Sub(m.lastSample).Seconds(); dt >= rateSampleMin.Seconds() {
			upInst := float64(curSent-m.lastSent) / dt
			downInst := float64(curRecv-m.lastRecv) / dt
			if m.lastSent == 0 && m.lastRecv == 0 && m.upRate == 0 && m.downRate == 0 {
				// First sample: seed directly so the first shown rate is the real
				// average over the stream's opening interval, not half of it.
				m.upRate, m.downRate = upInst, downInst
			} else {
				m.upRate = rateEWMAAlpha*upInst + (1-rateEWMAAlpha)*m.upRate
				m.downRate = rateEWMAAlpha*downInst + (1-rateEWMAAlpha)*m.downRate
			}
			m.lastSent, m.lastRecv, m.lastSample = curSent, curRecv, now
			c.streams[key] = m
		}
		out = append(out, proxystatus.Stream{
			ID:          key.id,
			Target:      m.target,
			AgeMS:       now.Sub(m.since).Milliseconds(),
			SentBytes:   curSent,
			RecvBytes:   curRecv,
			SentRateBps: m.upRate,
			RecvRateBps: m.downRate,
		})
	}
	slices.SortFunc(out, func(a, b proxystatus.Stream) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(b.AgeMS, a.AgeMS))
	})
	return out
}

// exitReachable reports whether any tunnel is live, so the interstitial can switch to a
// reload page.
func (c *Client) exitReachable() bool {
	return c.anySessionLive()
}

// statusOverride returns the one-shot status page for status.skysocks while the route is
// down, and nil for other hosts.
func (c *Client) statusOverride(host string) []byte {
	if surface, ok := proxystatus.Match(host); ok && surface == proxystatus.SurfaceSkysocks {
		return statusHTTPResponse(proxystatus.Render(c.statusSnapshot()))
	}
	return nil
}

// serveStatusPage accepts the CONNECT, reads the request and serves /ws as a WebSocket,
// else the rendered page. Write failures drop the conn.
func (c *Client) serveStatusPage(conn, stream net.Conn) {
	// stream is nil when the status host was recognized before any exit stream was
	// opened, which is the normal case: the page needs no exit.
	closeStream := func() {
		if stream != nil {
			stream.Close() //nolint:errcheck,gosec
		}
	}
	// CONNECT success with a dummy BND.ADDR/PORT so the browser proceeds to send
	// its HTTP request.
	if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	// status.skysocks is plaintext only, since the resolver CA forbids a .skysocks leaf. One
	// bounded read gets the request.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	buf := make([]byte, 2048)
	n, _ := conn.Read(buf)                //nolint:errcheck // best-effort; page is fixed
	_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck

	switch statusRequestPath(buf[:n]) {
	case "/ws":
		// status is served entirely in-process, so the exit-side yamux stream is
		// unused — close it now so the long-lived WS loop doesn't pin one open.
		closeStream()
		if !wsHandshake(conn, buf[:n]) {
			return
		}
		c.serveStatusWS(conn)
		return
	case proxystatus.FragmentPath:
		// The live region alone, polled by pages that cannot hold the WebSocket, such as under
		// netscrape.
		closeStream()
		_, _ = conn.Write(statusHTTPResponse(proxystatus.RenderFragment(c.statusSnapshot()))) //nolint:errcheck
		return
	case "/main.wasm":
		// The netview module for the GPU route-graph view is served same-origin, as the page's
		// strict context requires, with no exit round trip.
		closeStream()
		writeStatusWasmResponse(conn)
		return
	case "/wasm_exec.js":
		closeStream()
		_, _ = conn.Write(statusWasmExecResponse()) //nolint:errcheck
		return
	}

	body := proxystatus.Render(c.statusSnapshot())
	_, _ = conn.Write(statusHTTPResponse(body)) //nolint:errcheck
}

// writeStatusWasmResponse writes the raw HTTP/1.1 response carrying the
// netview module for /main.wasm, gzipped as embedded. The browser inflates it.
func writeStatusWasmResponse(w io.Writer) {
	if len(netview.WasmGz) == 0 {
		_, _ = w.Write(statusServiceUnavailable("no netview module in this build")) //nolint:errcheck
		return
	}
	var b bytes.Buffer
	b.WriteString("HTTP/1.1 200 OK\r\n")
	b.WriteString("Content-Type: application/wasm\r\n")
	b.WriteString("Content-Encoding: gzip\r\n")
	fmt.Fprintf(&b, "ETag: %s\r\n", netview.ETag)
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(netview.WasmGz))
	b.WriteString("Cache-Control: no-store\r\nConnection: close\r\n\r\n")
	b.Write(netview.WasmGz)
	_, _ = w.Write(b.Bytes()) //nolint:errcheck
}

// statusWasmExecResponse returns the raw HTTP/1.1 response for /wasm_exec.js,
// the netview module's loader. Small, so served uncompressed.
func statusWasmExecResponse() []byte {
	var b bytes.Buffer
	b.WriteString("HTTP/1.1 200 OK\r\n")
	b.WriteString("Content-Type: application/javascript; charset=utf-8\r\n")
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(netview.ExecJS))
	b.WriteString("Cache-Control: no-store\r\nConnection: close\r\n\r\n")
	b.Write(netview.ExecJS)
	return b.Bytes()
}

// statusServiceUnavailable builds a tiny 503 response (the page treats a failed
// wasm fetch as "graph unavailable" and keeps the tree view).
func statusServiceUnavailable(msg string) []byte {
	var b bytes.Buffer
	b.WriteString("HTTP/1.1 503 Service Unavailable\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(msg))
	b.WriteString("Cache-Control: no-store\r\nConnection: close\r\n\r\n")
	b.WriteString(msg)
	return b.Bytes()
}

// statusRequestPath returns the request line's path without query, or "/" if unparsable so
// the full page is served.
func statusRequestPath(req []byte) string {
	line := req
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	fields := bytes.Fields(line)
	if len(fields) < 2 {
		return "/"
	}
	p := fields[1]
	if i := bytes.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return string(p)
}

// The status.skysocks WebSocket (RFC6455) is hand-rolled, as the hijacked net.Conn has no
// ResponseWriter for a library to use.

// WebSocket timing. wsReadTimeout must exceed wsPingInterval so idle conns survive, and
// wsWriteTimeout stops a wedged browser from blocking.
const (
	wsPushInterval = time.Second
	wsPingInterval = 25 * time.Second
	wsReadTimeout  = 90 * time.Second
	wsWriteTimeout = 10 * time.Second

	// wsFragmentBufMax is the largest push buffer kept for the next tick.
	wsFragmentBufMax = 1 << 20
)

// RFC6455 opcodes (only the ones this endpoint uses).
const (
	wsOpText  = 0x1
	wsOpClose = 0x8
	wsOpPing  = 0x9
	wsOpPong  = 0xA
)

// wsGUID is the RFC6455 magic appended to Sec-WebSocket-Key before the SHA-1.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// wsHandshake completes the RFC6455 handshake from the buffered request. It returns false
// if the request is not a well-formed upgrade.
func wsHandshake(conn net.Conn, req []byte) bool {
	key := httpHeaderValue(req, "Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(httpHeaderValue(req, "Upgrade"), "websocket") {
		return false
	}
	sum := sha1.Sum([]byte(key + wsGUID)) //nolint:gosec // RFC6455 mandates SHA-1 here
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)) //nolint:errcheck
	_, err := conn.Write([]byte(resp))
	_ = conn.SetWriteDeadline(time.Time{}) //nolint:errcheck
	return err == nil
}

// httpHeaderValue returns the value of the named header (case-insensitive) from a
// raw HTTP request, or "" if absent.
func httpHeaderValue(req []byte, name string) string {
	for ln := range strings.SplitSeq(string(req), "\n") {
		ln = strings.TrimRight(ln, "\r")
		i := strings.IndexByte(ln, ':')
		if i < 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ln[:i]), name) {
			return strings.TrimSpace(ln[i+1:])
		}
	}
	return ""
}

// wsConn serializes server→client frame writes (the push loop, PONG replies and
// resync responses all share one conn) behind a mutex.
type wsConn struct {
	conn net.Conn
	mu   sync.Mutex
}

// write emits one server→client frame (never masked, per RFC6455) with a bounded
// write deadline.
func (w *wsConn) write(opcode byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)) //nolint:errcheck
	return wsWriteFrame(w.conn, opcode, payload)
}

// statusControlCmd is the JSON of a browser to server control frame, such as
// {"cmd":"resync"}.
type statusControlCmd struct {
	Cmd string `json:"cmd"`
}

// serveStatusWS pushes fragments and pings and reads commands until the browser leaves or
// closeC closes, so a restart cannot leak it.
func (c *Client) serveStatusWS(conn net.Conn) {
	w := &wsConn{conn: conn}
	stopC := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopC) }) }

	// Reader: browser→server frames. Blocks in wsReadFrame; the read deadline
	// (reset each iteration) plus closeC/stopC guarantee it can't wedge.
	go func() {
		defer stop()
		for {
			select {
			case <-stopC:
				return
			case <-c.closeC:
				return
			default:
			}
			_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout)) //nolint:errcheck
			op, payload, err := wsReadFrame(conn)
			if err != nil {
				return
			}
			switch op {
			case wsOpText:
				c.handleStatusControl(payload, w)
			case wsOpPing:
				if err := w.write(wsOpPong, payload); err != nil {
					return
				}
			case wsOpClose:
				return
			default:
				// wsOpPong / continuation / binary: ignore.
			}
		}
	}()

	// One buffer for every push instead of a fresh fragment each tick.
	var frag bytes.Buffer
	pushFragment := func() error {
		frag.Reset()
		proxystatus.WriteFragment(&frag, c.statusSnapshot())
		err := w.write(wsOpText, frag.Bytes())
		if frag.Cap() > wsFragmentBufMax {
			frag = bytes.Buffer{}
		}
		return err
	}

	// Push once immediately so the browser syncs without waiting a full tick.
	if err := pushFragment(); err != nil {
		stop()
		return
	}
	push := time.NewTicker(wsPushInterval)
	ping := time.NewTicker(wsPingInterval)
	defer push.Stop()
	defer ping.Stop()
	for {
		select {
		case <-c.closeC:
			stop()
			return
		case <-stopC:
			return
		case <-push.C:
			if err := pushFragment(); err != nil {
				stop()
				return
			}
		case <-ping.C:
			if err := w.write(wsOpPing, nil); err != nil {
				stop()
				return
			}
		}
	}
}

// handleStatusControl dispatches control frames, only "resync" for now.
// TODO(mux-control): mux ops need an app to visor RPC, then enable buttons in render.go.
func (c *Client) handleStatusControl(payload []byte, w *wsConn) {
	var cmd statusControlCmd
	if err := json.Unmarshal(payload, &cmd); err != nil {
		return
	}
	switch cmd.Cmd {
	case "resync":
		_ = w.write(wsOpText, proxystatus.RenderFragment(c.statusSnapshot())) //nolint:errcheck
	case "add_leg", "drop_leg", "mux_mode", "rebuild":
		// TODO(mux-control): wire once the app→visor mux-control RPC exists.
	default:
		// Unknown/unwired command: ignore.
	}
}

// wsWriteFrame writes one final unmasked RFC6455 frame, with 7, 16 or 64 bit length.
func wsWriteFrame(conn net.Conn, opcode byte, payload []byte) error {
	var hdr []byte
	b0 := byte(0x80) | opcode // FIN + opcode
	n := len(payload)
	switch {
	case n < 126:
		hdr = []byte{b0, byte(n)} //nolint:gosec // n<126 fits one byte
	case n < 1<<16:
		hdr = []byte{b0, 126, byte(n >> 8), byte(n)} //nolint:gosec // n<65536: high+low bytes
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n)) //nolint:gosec // len() is non-negative
		hdr = append([]byte{b0, 127}, ext[:]...)
	}
	if _, err := conn.Write(hdr); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	_, err := conn.Write(payload)
	return err
}

// wsReadFrame reads one client frame and unmasks it (RFC6455 §5.1). A 64-bit length is
// rejected as oversized.
func wsReadFrame(conn net.Conn) (opcode byte, payload []byte, err error) {
	h := make([]byte, 2)
	if _, err = io.ReadFull(conn, h); err != nil {
		return 0, nil, err
	}
	opcode = h[0] & 0x0f
	masked := h[1]&0x80 != 0
	n := int(h[1] & 0x7f)
	switch n {
	case 126:
		ext := make([]byte, 2)
		if _, err = io.ReadFull(conn, ext); err != nil {
			return 0, nil, err
		}
		n = int(ext[0])<<8 | int(ext[1])
	case 127:
		return 0, nil, fmt.Errorf("ws frame too large")
	}
	var mask []byte
	if masked {
		mask = make([]byte, 4)
		if _, err = io.ReadFull(conn, mask); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(conn, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return opcode, payload, nil
}

// statusSnapshot builds the status page data, the visor's view (ProxyStatus RPC) or a local
// minimum, overlaid with this client's own session state.
func (c *Client) statusSnapshot() proxystatus.Snapshot {
	snap := c.visorStatusSnapshot()
	if c.anySessionLive() {
		snap.Running = true
		snap.Note = fmt.Sprintf("session to the exit is up · %d open stream(s)", c.totalStreams())
		// A single tunnel adds no tunnel-count suffix to the note.
		if n := len(c.snapshotSessions()); n > 1 {
			snap.Note = fmt.Sprintf("%s · %d tunnels", snap.Note, n)
		}
		// yamux has no per-stream RTT, so each stream shows the route-group latency.
		snap.Streams = c.streamSnapshot()
		snap.Accept = c.accept.snapshot()
		if rgRTT := representativeRouteRTT(snap.Legs); rgRTT > 0 {
			for i := range snap.Streams {
				snap.Streams[i].LatencyMS = rgRTT
			}
		}
		// The visor has no yamux sessions, so overlay per-tunnel stream counts, matched by local
		// port.
		if counts := c.tunnelStreamCounts(); len(counts) > 0 {
			for i := range snap.Tunnels {
				if port := routing.Port(snap.Tunnels[i].LocalPort); port != 0 {
					if n, ok := counts[port]; ok {
						snap.Tunnels[i].OpenStreams = n
					}
				}
			}
		}
	} else {
		snap.Note = "no active session to the exit"
	}
	// Show exit-open timeouts in the note, since the tunnel looks up while the browser gets
	// nothing.
	if n := c.exitOpenTimeouts.Load(); n > 0 {
		snap.ExitOpenTimeouts = n
		snap.Note = fmt.Sprintf("%s · exit-open timeouts: %d", snap.Note, n)
	}
	// The range-split counters live in this process, so overlay them on the visor's base.
	snap.RangeSplit = c.rangeSplitSnapshot()
	return snap
}

// visorStatusSnapshot returns the visor's snapshot if it has real data, else the local
// base, so the page always works.
func (c *Client) visorStatusSnapshot() proxystatus.Snapshot {
	return baseStatusSnapshot(c.appCl)
}

// baseStatusSnapshot builds the base from the app RPC with a local fallback. It has no
// session facts, so the disconnected listener can share it.
func baseStatusSnapshot(appCl *app.Client) proxystatus.Snapshot {
	base := proxystatus.Snapshot{
		Surface: proxystatus.SurfaceSkysocks,
		App:     skyenv.SkysocksClientName,
	}
	if appCl == nil {
		return base
	}
	rich, err := appCl.ProxyStatus()
	if err != nil {
		return base
	}
	if len(rich.Legs) == 0 && len(rich.Logs) == 0 && len(rich.Events) == 0 {
		return base
	}
	if rich.Surface == "" {
		rich.Surface = proxystatus.SurfaceSkysocks
	}
	if rich.App == "" {
		rich.App = skyenv.SkysocksClientName
	}
	return rich
}

// statusHTTPResponse wraps the page in a close-delimited HTTP/1.1 response for the live
// browser conn.
func statusHTTPResponse(body []byte) []byte {
	var b bytes.Buffer
	b.WriteString("HTTP/1.1 200 OK\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n")
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	b.WriteString("Cache-Control: no-store\r\n")
	b.WriteString("Connection: close\r\n\r\n")
	b.Write(body)
	return b.Bytes()
}

// clearDeadlines removes the sniff read deadlines before the deadline-free data
// splice takes over.
func clearDeadlines(conns ...net.Conn) {
	for _, cn := range conns {
		_ = cn.SetReadDeadline(time.Time{}) //nolint:errcheck
	}
}

func (c *Client) close() {
	// A Close already under way would only make this goroutine wait on the
	// Once while every tunnel is torn down.
	select {
	case <-c.closeC:
		return
	default:
	}
	if c.appCl != nil {
		c.appCl.Log().Debug("Session failed, closing skysocks client")
	}
	if err := c.Close(); err != nil && c.appCl != nil {
		c.appCl.Log().Errorf("Error closing skysocks client: %v", err)
	}
}

// ListenIPC starts named-pipe based connection server for windows or unix socket for other OSes
func (c *Client) ListenIPC(client *ipc.Client) {
	if c.appCl == nil {
		return
	}
	listenIPC(client, skyenv.SkysocksClientName, c.appCl.Log(), func() {
		client.Close()
		if err := c.Close(); err != nil {
			c.appCl.Log().Errorf("Error closing skysocks-client: %v", err)
		}
	})
}

func (c *Client) setAppError(appErr error) {
	if err := c.appCl.SetError(appErr.Error()); err != nil {
		c.appCl.Log().Errorf("Failed to set error %v: %v", appErr, err)
	}
}

// Close implement io.Closer.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}

	var err error
	c.once.Do(func() {
		if c.appCl != nil {
			c.appCl.Log().Debug("Closing proxy client")
		}

		close(c.closeC)
		// Close every tunnel so reconnect builds fresh ones and pending pings unblock. All are
		// closed even after an error.
		for _, s := range c.snapshotSessions() {
			if s == nil {
				continue
			}
			if cerr := s.Close(); cerr != nil && err == nil {
				err = cerr
			}
		}
	})

	return err
}
