// Package skysocks pkg/skysocks/exit_open_hedge_test.go c4-app-proxy
package skysocks

import (
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"
)

func hedgeTestClient(first, second *yamux.Session) (*Client, *tunnelMeter, *tunnelMeter) {
	m1, m2 := &tunnelMeter{rttMs: 20}, &tunnelMeter{rttMs: 20}
	return &Client{
		sessions:  []*yamux.Session{first, second},
		recvStamp: map[*yamux.Session]*tunnelMeter{first: m1, second: m2},
		closeC:    make(chan struct{}),
	}, m1, m2
}

var hedgeTestRequest = browserRequest{
	greeting: []byte{0x05, 0x01, 0x00},
	req:      []byte{0x05, 0x01, 0x00, 0x01, 192, 0, 2, 1, 0, 80},
}

// TestExitOpenMovesOffASilentTunnel checks that a request on a tunnel whose route died is
// answered by another tunnel in about a second, and that the next one avoids the dead tunnel.
func TestExitOpenMovesOffASilentTunnel(t *testing.T) {
	dead, closeDead := newTestSession(t)
	defer closeDead()
	live, closeLive := newAnsweringSession(t)
	defer closeLive()
	c, mDead, mLive := hedgeTestClient(dead, live)

	st, err := dead.Open()
	require.NoError(t, err)
	started := time.Now()
	opened, err := c.openExitHedged(st, hedgeTestRequest)
	require.NoError(t, err)
	defer opened.Close() //nolint:errcheck
	require.Less(t, time.Since(started), 5*time.Second, "not the full exit-open timeout")
	require.Same(t, live, sessionOf(opened))
	require.True(t, mDead.onBench(time.Now()), "the silent tunnel sits out")
	require.False(t, mLive.onBench(time.Now()))
	require.Zero(t, c.exitOpenTimeouts.Load(), "the exit answered, so it is not charged")
	require.Same(t, live, c.pickSession())
}

// TestExitOpenKeepsASlowTunnelThatReceives checks that a tunnel that is slow but still
// receiving is not benched when another one answers first.
func TestExitOpenKeepsASlowTunnelThatReceives(t *testing.T) {
	slow, closeSlow := newAnsweringSessionAfter(t, 4*time.Second)
	defer closeSlow()
	live, closeLive := newAnsweringSession(t)
	defer closeLive()
	c, mSlow, _ := hedgeTestClient(slow, live)

	st, err := slow.Open()
	require.NoError(t, err)
	mSlow.stamp.Store(time.Now().Add(time.Hour).UnixNano())
	opened, err := c.openExitHedged(st, hedgeTestRequest)
	require.NoError(t, err)
	defer opened.Close() //nolint:errcheck
	require.Same(t, live, sessionOf(opened))
	require.False(t, mSlow.onBench(time.Now()))
}

// TestExitOpenStaysOnAPromptTunnel checks that a healthy exit gets one open, not two.
func TestExitOpenStaysOnAPromptTunnel(t *testing.T) {
	first, closeFirst := newAnsweringSession(t)
	defer closeFirst()
	other, closeOther := newAnsweringSession(t)
	defer closeOther()
	c, _, _ := hedgeTestClient(first, other)

	st, err := first.Open()
	require.NoError(t, err)
	opened, err := c.openExitHedged(st, hedgeTestRequest)
	require.NoError(t, err)
	defer opened.Close() //nolint:errcheck
	require.Same(t, first, sessionOf(opened))
	require.Zero(t, other.NumStreams())
}

// TestExitOpenMovesOffAClosedTunnel checks that a tunnel that closes during the open costs no
// request.
func TestExitOpenMovesOffAClosedTunnel(t *testing.T) {
	closing, closeClosing := newTestSession(t)
	defer closeClosing()
	live, closeLive := newAnsweringSession(t)
	defer closeLive()
	c, _, _ := hedgeTestClient(closing, live)

	st, err := closing.Open()
	require.NoError(t, err)
	time.AfterFunc(50*time.Millisecond, func() { closing.Close() }) //nolint:errcheck,gosec
	opened, err := c.openExitHedged(st, hedgeTestRequest)
	require.NoError(t, err)
	defer opened.Close() //nolint:errcheck
	require.Same(t, live, sessionOf(opened))
}
