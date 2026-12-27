package skysocks

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// noteRecorder collects the tunnel events a Client reports to the visor, in
// order, the way the router's ring would see them.
type noteRecorder struct {
	mu   sync.Mutex
	got  []tunnelNote
	done chan struct{}
	want int
}

func newNoteRecorder(want int) *noteRecorder {
	return &noteRecorder{done: make(chan struct{}), want: want}
}

func (n *noteRecorder) note(port routing.Port, event, reason, role string) error {
	n.mu.Lock()
	n.got = append(n.got, tunnelNote{port: port, event: event, reason: reason, role: role})
	if len(n.got) == n.want {
		close(n.done)
	}
	n.mu.Unlock()
	return nil
}

func (n *noteRecorder) events() []tunnelNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]tunnelNote(nil), n.got...)
}

// failoverActiveRTT is the active tunnel's RTT in these tests. Standby RTTs are relative to
// it and nothing depends on its value.
const failoverActiveRTT = 30

// failoverClient builds one active tunnel and a standby per RTT in ms, on ports 1000+i in
// session order.
func failoverClient(t *testing.T, standbyRTT ...float64) (*Client, []*yamux.Session, func()) {
	t.Helper()
	c := &Client{closeC: make(chan struct{}), streams: map[streamKey]streamMeta{}}
	c.recvStamp = map[*yamux.Session]*tunnelMeter{}
	c.standby = map[*yamux.Session]bool{}
	closers := make([]func(), 0, 1+len(standbyRTT))
	sessions := make([]*yamux.Session, 0, 1+len(standbyRTT))

	add := func(rttMs float64, standby bool) {
		s, closeS := newTestSession(t)
		closers = append(closers, closeS)
		m := new(tunnelMeter)
		m.rttMs = rttMs
		m.port = routing.Port(1000 + len(sessions)) //nolint:gosec // G115: small test port
		m.stamp.Store(time.Now().UnixNano())
		c.sessions = append(c.sessions, s)
		c.recvStamp[s] = m
		if standby {
			c.standby[s] = true
		}
		sessions = append(sessions, s)
	}
	add(failoverActiveRTT, false)
	for _, rtt := range standbyRTT {
		add(rtt, true)
	}
	c.SetTunnelTarget(1)
	return c, sessions, func() {
		for _, fn := range closers {
			fn()
		}
	}
}

// TestRetireTunnel_PromotesTheBestStandbyInTheSameTick checks that a dead active tunnel is
// replaced from standby before the tick ends.
func TestRetireTunnel_PromotesTheBestStandbyInTheSameTick(t *testing.T) {
	c, s, cleanup := failoverClient(t, 200, 40)
	defer cleanup()
	active, slow, fast := s[0], s[1], s[2]

	require.True(t, c.retireTunnel(active, "liveness: no pong and no bytes for 47s"))

	// Synchronously, with no waiting: the promote is part of the retire.
	require.False(t, c.Standby(fast), "the lowest-RTT standby takes the active slot")
	require.True(t, c.Standby(slow), "only ONE tunnel is promoted per death")
	require.Equal(t, 1, c.activeLiveCount())
	require.Same(t, fast, c.pickSessionFor(pickAny), "and the next stream lands on it at once")
}

// A STANDBY tunnel dying is not a failover: nothing was carrying streams, so
// nothing is promoted. Only the pool fill answers it.
func TestRetireTunnel_StandbyDeathPromotesNothing(t *testing.T) {
	c, s, cleanup := failoverClient(t, 200, 40)
	defer cleanup()

	require.True(t, c.retireTunnel(s[1], "tunnel session closed"))
	require.True(t, c.Standby(s[2]), "the surviving standby stays in the pool")
	require.Equal(t, 1, c.activeLiveCount())
}

// TestRetireTunnel_IsOnceOnly checks one promote per death, since a dead tunnel may be seen
// again and would drain the pool.
func TestRetireTunnel_IsOnceOnly(t *testing.T) {
	c, s, cleanup := failoverClient(t, 200, 40)
	defer cleanup()

	require.True(t, c.retireTunnel(s[0], "first sighting"))
	for range 5 {
		require.False(t, c.retireTunnel(s[0], "same tunnel, later tick"))
	}
	require.True(t, c.Standby(s[1]), "exactly one standby was spent")
	require.Equal(t, 1, c.activeLiveCount())
}

// TestMaybeRedial_StandsDownAfterAFailoverPromote checks that no re-dial happens once a
// promote has made the active set whole.
func TestMaybeRedial_StandsDownAfterAFailoverPromote(t *testing.T) {
	c, s, cleanup := failoverClient(t, 40)
	defer cleanup()

	var redials atomic.Int64
	c.SetTunnelRedial(func() (net.Conn, error) {
		redials.Add(1)
		conn, closeConn := newTestTunnelConn(t)
		t.Cleanup(closeConn)
		return conn, nil
	})

	require.True(t, c.retireTunnel(s[0], "liveness"))
	c.maybeRedial(c.liveSessionCount())
	require.Eventually(t, func() bool { return !c.redialInFlight.Load() }, time.Second, 5*time.Millisecond)
	require.Zero(t, redials.Load(), "the promoted standby IS the replacement; rebuilding a route group on top of it is the churn criterion 6 forbids")
}

// ...and the converse: with an empty pool there is nothing to promote, so the
// re-dial is still the answer and still adds an ACTIVE tunnel.
func TestMaybeRedial_StillFiresWhenThePoolIsEmpty(t *testing.T) {
	c, s, cleanup := failoverClient(t)
	defer cleanup()
	// Two active tunnels, one of which is about to die, so the client is not in
	// total collapse (which the app's --reconnect owns, not the re-dial).
	extra, closeExtra := newTestTunnelConn(t)
	defer closeExtra()
	require.NoError(t, c.AddTunnel(extra))
	c.SetTunnelTarget(2)

	var redials atomic.Int64
	c.SetTunnelRedial(func() (net.Conn, error) {
		redials.Add(1)
		conn, closeConn := newTestTunnelConn(t)
		t.Cleanup(closeConn)
		return conn, nil
	})

	require.True(t, c.retireTunnel(s[0], "liveness"))
	require.Equal(t, 1, c.activeLiveCount())
	c.maybeRedial(c.liveSessionCount())
	require.Eventually(t, func() bool { return redials.Load() == 1 }, time.Second, 5*time.Millisecond)
}

// TestTunnelEvents_ReachTheVisorInOrderWithRoles checks that retire then promote reach the
// visor, by local port, with the new role.
func TestTunnelEvents_ReachTheVisorInOrderWithRoles(t *testing.T) {
	c, s, cleanup := failoverClient(t, 40)
	defer cleanup()
	rec := newNoteRecorder(2)
	c.muxNote = rec.note
	c.startMuxNotes()
	defer close(c.closeC)

	require.True(t, c.retireTunnel(s[0], "liveness: no pong and no bytes for 47s"))

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatalf("events did not reach the visor: %+v", rec.events())
	}
	got := rec.events()
	require.Equal(t, router.MuxEventTunnelRetired, got[0].event)
	require.EqualValues(t, 1000, got[0].port, "the dead tunnel is named by its own port")
	require.Equal(t, "liveness: no pong and no bytes for 47s", got[0].reason)
	require.Empty(t, got[0].role, "a retire says a tunnel is gone, not what it became")

	require.Equal(t, router.MuxEventTunnelPromoted, got[1].event)
	require.EqualValues(t, 1001, got[1].port, "the promoted tunnel is named by ITS port")
	require.Equal(t, "failover: active tunnel died", got[1].reason)
	require.Equal(t, TunnelRoleActive, got[1].role, "so `visor state --select mux_route_groups` is right after the switch")
}

// Parking is the promote's counterpart, so churn is countable in both
// directions, and it re-labels the group too.
func TestParkTunnel_MarksStandbyAndReportsIt(t *testing.T) {
	c, s, cleanup := failoverClient(t, 40)
	defer cleanup()
	rec := newNoteRecorder(1)
	c.muxNote = rec.note
	c.startMuxNotes()
	defer close(c.closeC)

	require.True(t, c.parkTunnel(s[0], "promoter: standby beat active by 1.3x for 15 s"))
	require.True(t, c.Standby(s[0]))
	require.False(t, c.parkTunnel(s[0], "already parked"), "parking a standby tunnel is a no-op")

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the park never reached the visor")
	}
	got := rec.events()
	require.Len(t, got, 1, "the second park reported nothing")
	require.Equal(t, router.MuxEventTunnelParked, got[0].event)
	require.Equal(t, TunnelRoleStandby, got[0].role)
}

// TestPromoteBestStandby_PrefersAFreshTunnelOverAStaleFasterOne checks that a silent tunnel
// ranks behind answering ones but stays eligible.
func TestPromoteBestStandby_PrefersAFreshTunnelOverAStaleFasterOne(t *testing.T) {
	c, s, cleanup := failoverClient(t, 5, 80)
	defer cleanup()
	stale, fresh := s[1], s[2]
	c.recvStamp[stale].stamp.Store(time.Now().Add(-10 * standbyRTTStale).UnixNano())

	require.Same(t, fresh, c.promoteBestStandby("failover: active tunnel died"))
	require.True(t, c.Standby(stale))

	// With only the stale one left, it is promoted anyway.
	require.True(t, c.retireTunnel(fresh, "liveness"))
	require.False(t, c.Standby(stale), "a stale standby still beats an 8-9 s route setup")
}

// TestFailover_ActiveDiesStandbyPromotedRefillLandsStandby checks that a death is answered
// from the pool and the refill lands in standby, never active.
func TestFailover_ActiveDiesStandbyPromotedRefillLandsStandby(t *testing.T) {
	c, s, cleanup := failoverClient(t, 60, 45)
	defer cleanup()
	active, held1, held2 := s[0], s[1], s[2]

	var closers []func()
	defer func() {
		for _, fn := range closers {
			fn()
		}
	}()
	c.SetStandbyPool(4)
	// This test counts dials, so hold the fill to one at a time (the concurrent
	// fill has its own tests in client_standby_test.go).
	require.True(t, router.SetSetupFillInflight(1))
	t.Cleanup(routersettings.Reset)
	c.SetPoolDial(func() (net.Conn, error) {
		conn, closeConn := newTestTunnelConn(t)
		closers = append(closers, closeConn)
		return conn, nil
	})

	// 1. the active tunnel dies, and a HELD tunnel takes the slot at once.
	require.True(t, c.retireTunnel(active, "liveness: no pong and no bytes for 47s"))
	require.False(t, c.Standby(held2), "the lower-RTT held tunnel is the replacement")
	require.True(t, c.Standby(held1))
	require.Equal(t, 1, c.activeLiveCount(), "the active width is whole again with no dial at all")

	// 2. the death re-armed the fill; the replacement route lands in the POOL.
	c.armPoolFill()
	c.maybePoolFill()
	waitFill(t, c)
	held, standby, _, _, _ := c.StandbyPoolState()
	require.Equal(t, 3, held)
	require.Equal(t, 2, standby, "a fresh dial joins the pool, never the active set")
	require.Equal(t, 1, c.activeLiveCount())

	// 3. and the active tunnel is still the one that was MEASURED, so a lone
	// stream does not ride the newest route on the strength of one ping.
	require.Same(t, held2, c.pickSessionFor(pickAny))
}

// An empty pool promotes nothing and says so, rather than picking a closed or
// an already-active session.
func TestPromoteBestStandby_EmptyPool(t *testing.T) {
	c, _, cleanup := failoverClient(t)
	defer cleanup()
	require.Nil(t, c.promoteBestStandby("failover: active tunnel died"))
	require.Equal(t, 1, c.activeLiveCount())
}

// TestRetireTunnel_PoolFillWaitsOneProbeInterval checks that the refill dial waits one probe
// interval, so the dead tunnel's first hop can recover.
func TestRetireTunnel_PoolFillWaitsOneProbeInterval(t *testing.T) {
	for _, tc := range []struct {
		name       string
		probe      time.Duration
		duringHold int64
	}{
		{"one probe interval holds the dial off", time.Minute, 0},
		{"no interval configured dials at once", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s, cleanup := failoverClient(t, 45)
			defer cleanup()
			c.probeInterval = tc.probe

			var dials atomic.Int64
			var closers []func()
			defer func() {
				for _, fn := range closers {
					fn()
				}
			}()
			c.SetStandbyPool(2)
			c.SetPoolDial(func() (net.Conn, error) {
				dials.Add(1)
				conn, closeConn := newTestTunnelConn(t)
				closers = append(closers, closeConn)
				return conn, nil
			})

			require.True(t, c.retireTunnel(s[0], "liveness: no pong and no bytes for 47s"))
			require.Equal(t, 1, c.activeLiveCount(), "the failover promote is immediate either way")

			c.redialMu.Lock()
			armed, retryAt := c.poolArmed, c.poolRetryAt
			c.redialMu.Unlock()
			require.True(t, armed, "the death still arms the fill; only the dial waits")
			require.Equal(t, tc.probe > 0, !retryAt.IsZero(), "the wait is the existing poolRetryAt gate")

			for range 5 {
				c.maybePoolFill()
				waitFill(t, c)
			}
			require.EqualValues(t, tc.duringHold, dials.Load())

			// The window passes and the same armed fill dials on its own: the
			// hold-off is a wait, never a cancel.
			c.redialMu.Lock()
			c.poolRetryAt = time.Time{}
			c.redialMu.Unlock()
			c.maybePoolFill()
			waitFill(t, c)
			require.EqualValues(t, 1, dials.Load())
			_, standby, _, _, _ := c.StandbyPoolState()
			require.Equal(t, 1, standby, "and the refill still lands in the pool")
		})
	}
}
