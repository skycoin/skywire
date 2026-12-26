// Package dmsg pkg/dmsg/dmsg/relay_inproc_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestAttachInProcess checks the guest holds one session and the host sees the guest's own
// key.
func TestAttachInProcess(t *testing.T) {
	host, hostPK := newLocalRelayTestClient(t, "inproc-host", false, DefaultClientMaxRelayedStreams)
	defer host.Close() //nolint:errcheck

	guest, guestPK := newLocalRelayTestClient(t, "inproc-guest", true, 0)
	defer guest.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, AttachInProcess(ctx, host, guest, 70, nil))

	go guest.Serve(ctx)

	select {
	case <-guest.Ready():
	case <-ctx.Done():
		t.Fatal("in-process guest never became ready")
	}

	sessions := guest.AllSessions()
	require.Len(t, sessions, 1, "a guest holds exactly one session: its host")
	require.Equal(t, hostPK, sessions[0].RemotePK())
	require.Equal(t, CarrierSkynet, sessions[0].Carrier())

	require.Eventually(t, func() bool {
		return slices.Contains(host.RelaySessions(), guestPK)
	}, 10*time.Second, 50*time.Millisecond,
		"the host must see the guest under the guest's OWN key")
}

func TestAttachInProcessRejects(t *testing.T) {
	host, hostPK := newLocalRelayTestClient(t, "inproc-host-2", false, DefaultClientMaxRelayedStreams)
	defer host.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("nil client", func(t *testing.T) {
		require.Error(t, AttachInProcess(ctx, host, nil, 70, nil))
	})

	// Two dmsg clients on one key evict each other from every shared server,
	// so a guest that is really its host is named at startup, not debugged.
	t.Run("guest shares the host key", func(t *testing.T) {
		err := AttachInProcess(ctx, host, host, 70, nil)
		require.ErrorContains(t, err, "shares the host's key")
	})

	// The dialer refuses anything that is not this host over skynet, so a
	// guest whose relay peers were repointed fails loudly.
	t.Run("dialer refuses another carrier", func(t *testing.T) {
		d := host.InProcessRelayDialer(ctx, nil)
		_, err := d(ctx, "tcp", SkynetAddr(hostPK, 70))
		require.ErrorContains(t, err, "unsupported carrier")
	})

	t.Run("dialer refuses another host", func(t *testing.T) {
		other, otherPK := newLocalRelayTestClient(t, "inproc-other", true, 0)
		defer other.Close() //nolint:errcheck
		d := host.InProcessRelayDialer(ctx, nil)
		_, err := d(ctx, CarrierSkynet, SkynetAddr(otherPK, 70))
		require.ErrorContains(t, err, "host is")
	})
}

// TestInProcessGuestNotChargedRelayBudget checks that a zero cap does not refuse the host's
// own guest, which has nowhere to fall back.
func TestInProcessGuestNotChargedRelayBudget(t *testing.T) {
	hostPK, hostSK := cipher.GenerateKeyPair()
	// Zero cap: this host relays for nobody. Its OWN guest must still work.
	host := NewClient(hostPK, hostSK, disc.NewMock(0), &Config{MinSessions: 1})
	host.SetLogger(logging.MustGetLogger("budget-host"))
	defer host.Close() //nolint:errcheck

	guestPK, guestSK := cipher.GenerateKeyPair()
	guest := NewClient(guestPK, guestSK, disc.NewMock(0), &Config{
		MinSessions: 1, RelayOnly: true, NoRegister: true,
	})
	guest.SetLogger(logging.MustGetLogger("budget-guest"))
	defer guest.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, AttachInProcess(ctx, host, guest, 70, nil))
	go guest.Serve(ctx) //nolint:errcheck

	select {
	case <-guest.Ready():
	case <-ctx.Done():
		t.Fatal("guest never attached to its host")
	}

	// The guest can be Ready before the host has stored the session.
	var ses *SessionCommon
	require.Eventually(t, func() bool {
		var ok bool
		ses, ok = host.relaySession(guestPK)
		return ok
	}, 10*time.Second, 50*time.Millisecond, "host must hold the guest's relay session")

	require.True(t, ses.relayInbound, "an attached session is always relayInbound")
	require.True(t, ses.relayLocal, "an in-process attach is the host's OWN service, not a third party")
	// The whole point: a zero budget refuses third parties without touching the
	// host's own guest.
	require.LessOrEqual(t, host.maxRelayedStreams, 0, "this host relays for nobody")
}
