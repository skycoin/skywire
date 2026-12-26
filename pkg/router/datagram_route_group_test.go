// Package router unit tests for DatagramRouteGroup alone (#2607), calling Handle directly
// with crafted packets.

package router

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// newTestDatagramGroup builds a DatagramRouteGroup with a minimal descriptor and no rules.
func newTestDatagramGroup(t *testing.T) *DatagramRouteGroup {
	t.Helper()
	srcPK, _ := cipher.GenerateKeyPair()
	dstPK, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(srcPK, dstPK, 100, 200)
	return NewDatagramRouteGroup(nil, nil, desc, nil)
}

func TestDatagramRouteGroupHandleDeliversToReadFrom(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// Craft a DatagramPacket with a known payload and feed it via
	// Handle. ReadFrom should deliver it exactly.
	payload := []byte("hello-over-udp-skynet")
	pkt, err := routing.MakeDatagramPacket(routing.RouteID(1), payload)
	require.NoError(t, err)

	require.NoError(t, dg.Handle(pkt))

	buf := make([]byte, 1500)
	require.NoError(t, dg.SetReadDeadline(time.Now().Add(time.Second)))
	n, addr, err := dg.ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, payload, buf[:n])
	assert.Equal(t, dg.RemoteAddr().String(), addr.String())
}

func TestDatagramRouteGroupHandleRejectsNonDatagramPacket(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// Handle must reject a misrouted DataPacket, not feed it into readCh.
	pkt, err := routing.MakeDataPacket(routing.RouteID(1), []byte("not a datagram"))
	require.NoError(t, err)

	err = dg.Handle(pkt)
	require.Error(t, err)
}

func TestDatagramRouteGroupReadFromBlocksUntilDeadline(t *testing.T) {
	// synctest's fake clock makes the 50ms deadline exact and instant.
	synctest.Test(t, func(t *testing.T) {
		dg := newTestDatagramGroup(t)
		defer dg.Close() //nolint:errcheck

		require.NoError(t, dg.SetReadDeadline(time.Now().Add(50*time.Millisecond)))

		buf := make([]byte, 1500)
		start := time.Now()
		n, _, err := dg.ReadFrom(buf)
		elapsed := time.Since(start)

		assert.Equal(t, 0, n)
		require.Error(t, err)
		var terr net.Error
		if assert.ErrorAs(t, err, &terr) {
			assert.True(t, terr.Timeout(), "expected timeout error, got %v", err)
		}
		assert.Equal(t, 50*time.Millisecond, elapsed, "ReadFrom must block until exactly the deadline")
	})
}

func TestDatagramRouteGroupCloseUnblocksReadFrom(t *testing.T) {
	// synctest.Wait blocks until every bubbled goroutine is blocked, so no sleep is needed.
	synctest.Test(t, func(t *testing.T) {
		dg := newTestDatagramGroup(t)

		done := make(chan error, 1)
		go func() {
			buf := make([]byte, 1500)
			_, _, err := dg.ReadFrom(buf)
			done <- err
		}()

		// Wait until the goroutine is durably blocked inside ReadFrom.
		synctest.Wait()

		require.NoError(t, dg.Close())

		// Close must unblock ReadFrom, or the non-blocking read below fails.
		synctest.Wait()
		select {
		case err := <-done:
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrClosed)
		default:
			t.Fatal("Close did not unblock ReadFrom")
		}
	})
}

func TestDatagramRouteGroupCloseIsIdempotent(t *testing.T) {
	dg := newTestDatagramGroup(t)
	require.NoError(t, dg.Close())
	require.NoError(t, dg.Close())
	require.NoError(t, dg.Close())
}

func TestDatagramRouteGroupWriteToTooBigRejected(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	oversized := make([]byte, dg.MaxPayload()+1)
	n, err := dg.WriteTo(oversized, dg.RemoteAddr())
	assert.Equal(t, 0, n)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPayloadTooBig)
}

func TestDatagramRouteGroupWriteToWithNoRulesFails(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// No AddRule call — WriteTo has nothing to send through.
	// Must fail rather than silently succeed.
	n, err := dg.WriteTo([]byte("hi"), dg.RemoteAddr())
	assert.Equal(t, 0, n)
	require.Error(t, err)
}

func TestDatagramRouteGroupWriteToWrongAddrRejected(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// A write to a different remote must be refused, not routed elsewhere.
	otherPK, _ := cipher.GenerateKeyPair()
	wrongDesc := routing.NewRouteDescriptor(otherPK, otherPK, 9, 9)
	wrongAddr := wrongDesc.Src()

	n, err := dg.WriteTo([]byte("hi"), wrongAddr)
	assert.Equal(t, 0, n)
	require.Error(t, err)
}

func TestDatagramRouteGroupInboundDroppedWhenReadChFull(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// Fill readCh without reading, so the next Handle bumps inboundDropped.
	capacity := cap(dg.readCh)
	for range capacity {
		pkt, err := routing.MakeDatagramPacket(routing.RouteID(1), []byte("x"))
		require.NoError(t, err)
		require.NoError(t, dg.Handle(pkt))
	}
	assert.Equal(t, uint64(0), dg.InboundDropped(), "shouldn't drop before queue is full")

	// One more — readCh is full, this one must drop.
	overflow, err := routing.MakeDatagramPacket(routing.RouteID(1), []byte("dropped"))
	require.NoError(t, err)
	require.NoError(t, dg.Handle(overflow))
	assert.Equal(t, uint64(1), dg.InboundDropped(), "expected one drop after capacity exceeded")
}

func TestDatagramRouteGroupHandleAfterCloseReturnsClosedPipe(t *testing.T) {
	dg := newTestDatagramGroup(t)
	require.NoError(t, dg.Close())

	pkt, err := routing.MakeDatagramPacket(routing.RouteID(1), []byte("late"))
	require.NoError(t, err)
	err = dg.Handle(pkt)
	require.Error(t, err)
	assert.ErrorIs(t, err, io.ErrClosedPipe)
}

func TestDatagramRouteGroupIsAlive(t *testing.T) {
	dg := newTestDatagramGroup(t)

	assert.True(t, dg.Alive(), "fresh group should be alive")

	// Simulate accumulated write failures.
	dg.consecutiveWriteFailures.Store(maxConsecutiveWriteFailures)
	assert.False(t, dg.Alive(), "group with maxed-out failures should not be alive")

	dg.consecutiveWriteFailures.Store(0)
	require.NoError(t, dg.Close())
	assert.False(t, dg.Alive(), "closed group should not be alive")
}

func TestDatagramRouteGroupSatisfiesPacketConn(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck
	// Also asserted in datagram_route_group.go, repeated to show in go test output.
	var _ net.PacketConn = dg
	var _ Group = dg
}

func TestDatagramRouteGroupWithCiphersRoundTrip(t *testing.T) {
	// Checks the seal and open wiring on DatagramRouteGroup, feeding a sealed datagram through
	// Handle to ReadFrom without a router.

	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	// Sealer and opener share the master and bindPK, which is the local end's PK.
	out, in, _, _ := newTestPair(t, nil)
	dg.SetCiphers(out, in)

	// MaxPayload must now reflect the AEAD overhead.
	assert.Equal(t, MaxDatagramPlaintext, dg.MaxPayload(),
		"with cipher installed, MaxPayload should subtract AEAD overhead")

	// The peer's outbound cipher matches our inbound one by the role pairing in newTestPair.
	plaintext := []byte("inbound-datagram-via-cipher")
	sealed, err := out.Seal(1, plaintext)
	require.NoError(t, err)

	pkt, err := routing.MakeDatagramPacket(routing.RouteID(1), sealed)
	require.NoError(t, err)

	require.NoError(t, dg.Handle(pkt))

	buf := make([]byte, 1500)
	require.NoError(t, dg.SetReadDeadline(time.Now().Add(time.Second)))
	n, _, err := dg.ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, plaintext, buf[:n])
}

func TestDatagramRouteGroupHandleAEADFailureDropsSilently(t *testing.T) {
	dg := newTestDatagramGroup(t)
	defer dg.Close() //nolint:errcheck

	out, in, _, _ := newTestPair(t, nil)
	dg.SetCiphers(out, in)

	// Build a forged "sealed" payload — random bytes of the correct
	// length. Auth tag will not verify.
	forged := make([]byte, DatagramOverhead+16)
	for i := range forged {
		forged[i] = byte(i)
	}
	pkt, err := routing.MakeDatagramPacket(routing.RouteID(1), forged)
	require.NoError(t, err)

	// Handle returns nil, since surfacing the failure would leak timing. The counter must rise.
	require.NoError(t, dg.Handle(pkt))
	assert.Equal(t, uint64(1), dg.AEADAuthFailures(),
		"forged datagram should bump aeadAuthFailures")

	// And the readCh must remain empty — the forged datagram must
	// NOT have been delivered.
	require.NoError(t, dg.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	buf := make([]byte, 1500)
	_, _, err = dg.ReadFrom(buf)
	require.Error(t, err)
	var terr net.Error
	require.ErrorAs(t, err, &terr)
	assert.True(t, terr.Timeout())
}
