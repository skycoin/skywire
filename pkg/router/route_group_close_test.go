package router

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// blockingTransport implements network.Transport with a Write that blocks forever,
// simulating a dead transport connection.
type blockingTransport struct {
	writeCh  chan struct{}
	pk1, pk2 cipher.PubKey
}

func newBlockingTransport() *blockingTransport {
	pk1, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	return &blockingTransport{
		writeCh: make(chan struct{}),
		pk1:     pk1,
		pk2:     pk2,
	}
}

func (bt *blockingTransport) Write([]byte) (int, error) {
	select {
	case <-bt.writeCh:
	default:
		close(bt.writeCh)
	}
	select {} // block forever
}

func (bt *blockingTransport) Read([]byte) (int, error)         { select {} }
func (bt *blockingTransport) Close() error                     { return nil }
func (bt *blockingTransport) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (bt *blockingTransport) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (bt *blockingTransport) SetDeadline(time.Time) error      { return nil }
func (bt *blockingTransport) SetReadDeadline(time.Time) error  { return nil }
func (bt *blockingTransport) SetWriteDeadline(time.Time) error { return nil }
func (bt *blockingTransport) LocalPK() cipher.PubKey           { return bt.pk1 }
func (bt *blockingTransport) RemotePK() cipher.PubKey          { return bt.pk2 }
func (bt *blockingTransport) LocalPort() uint16                { return 0 }
func (bt *blockingTransport) RemotePort() uint16               { return 0 }
func (bt *blockingTransport) LocalRawAddr() net.Addr           { return &net.TCPAddr{} }
func (bt *blockingTransport) RemoteRawAddr() net.Addr          { return &net.TCPAddr{} }
func (bt *blockingTransport) Network() types.Type              { return "test" }

func createTestRouteGroupWithBlockingTransport(t *testing.T) (*RouteGroup, *blockingTransport) {
	t.Helper()

	l := logging.NewMasterLogger()
	rt := routing.NewTable(l.PackageLogger("rgt"))

	pk1, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(pk1, pk2, 1, 2)

	rg := NewRouteGroup(DefaultRouteGroupConfig(), rt, desc, l)

	tpID := uuid.New()
	fwdRule := routing.ForwardRule(DefaultRouteKeepAlive, 1, 2, tpID, pk2, pk1, 1, 2)
	rt.SaveRule(fwdRule) //nolint:errcheck,gosec

	conn := newBlockingTransport()
	mt := transport.NewManagedTransportForTest(conn)
	mt.Entry = transport.Entry{
		ID:   tpID,
		Type: "test",
	}

	rg.mu.Lock()
	setTestLegs(rg, []*transport.ManagedTransport{mt}, []routing.Rule{fwdRule}, nil)
	rg.mu.Unlock()

	return rg, conn
}

// TestRouteGroupCloseDeadTransport verifies that Close() on a route group
// with a dead (blocking) transport completes within a bounded time instead
// of deadlocking. Regression test for GC deadlock where broadcastClosePackets
// blocked forever on context.Background(), holding rg.mu.
func TestRouteGroupCloseDeadTransport(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)

	done := make(chan error, 1)
	go func() {
		done <- rg.Close()
	}()

	select {
	case err := <-done:
		t.Logf("Close completed (err=%v)", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Close() deadlocked on dead transport — did not complete within 10 seconds")
	}
}

// TestRouteGroupCloseNoGoroutineLeak verifies that after closing a route group
// with a dead transport, the waitForCloseRouteGroup goroutine is cleaned up.
func TestRouteGroupCloseNoGoroutineLeak(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)

	rg.Close() //nolint:errcheck,gosec

	time.Sleep(200 * time.Millisecond)

	// closeDone() is closed when the close completes (or is force-completed on
	// timeout). Read it through the accessor, not the field: the field is
	// written by whichever goroutine initiates the close.
	select {
	case <-rg.closeDone():
		// channel closed — no leak
	case <-time.After(2 * time.Second):
		t.Fatal("closeDoneCh not closed after Close() timeout — goroutine leak")
	}
}

// TestGCDoesNotDeadlockOnStuckClose simulates the GC calling Close() while
// another Close() is already stuck on a dead transport. The second Close()
// must complete within a bounded time.
func TestGCDoesNotDeadlockOnStuckClose(t *testing.T) {
	rg, conn := createTestRouteGroupWithBlockingTransport(t)

	var wg sync.WaitGroup
	wg.Go(func() {
		rg.Close() //nolint:errcheck,gosec
	})

	// Wait for write to actually block
	<-conn.writeCh

	gcDone := make(chan struct{})
	go func() {
		rg.Close() //nolint:errcheck,gosec
		close(gcDone)
	}()

	select {
	case <-gcDone:
		t.Log("GC close completed without deadlock")
	case <-time.After(15 * time.Second):
		t.Fatal("GC deadlocked trying to close route group")
	}

	wg.Wait()
}

// TestSendKeepAliveDeadTransport verifies that sendKeepAlive() doesn't block
// forever when a transport is dead. Previously it used context.Background()
// while holding rg.mu, causing the same deadlock pattern as broadcastClosePackets.
func TestSendKeepAliveDeadTransport(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)

	done := make(chan error, 1)
	go func() {
		done <- rg.sendKeepAlive()
	}()

	select {
	case err := <-done:
		require.Error(t, err) // should return context deadline exceeded
		t.Logf("sendKeepAlive returned: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("sendKeepAlive() deadlocked on dead transport")
	}
}

// TestSendHandshakeDeadTransport verifies that sendHandshake() doesn't block
// forever when a transport is dead.
func TestSendHandshakeDeadTransport(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)

	done := make(chan error, 1)
	go func() {
		done <- rg.sendHandshake(true)
	}()

	select {
	case err := <-done:
		require.Error(t, err) // should return context deadline exceeded or ErrNoSuitableTransport
		t.Logf("sendHandshake returned: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("sendHandshake() deadlocked on dead transport")
	}
}

// TestWritePacketRespectsContext verifies that WritePacket on ManagedTransport
// returns when the context is canceled, even if the underlying Write blocks.
func TestWritePacketRespectsContext(t *testing.T) {
	conn := newBlockingTransport()
	mt := transport.NewManagedTransportForTest(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	packet := routing.MakeKeepAlivePacket(1)

	done := make(chan error, 1)
	go func() {
		done <- mt.WritePacket(ctx, packet)
	}()

	select {
	case err := <-done:
		require.Error(t, err)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("WritePacket did not respect context cancellation")
	}
}

// TestConcurrentKeepAliveAndClose verifies that sendKeepAlive and Close
// don't deadlock when called concurrently with a dead transport.
func TestConcurrentKeepAliveAndClose(t *testing.T) {
	rg, conn := createTestRouteGroupWithBlockingTransport(t)

	// Start keepalive — it will block on the dead transport
	kaStarted := make(chan struct{})
	go func() {
		close(kaStarted)
		rg.sendKeepAlive() //nolint:errcheck,gosec
	}()
	<-kaStarted

	// Wait for the write to actually block
	<-conn.writeCh

	// Now try to Close — should not deadlock
	closeDone := make(chan struct{})
	go func() {
		rg.Close() //nolint:errcheck,gosec
		close(closeDone)
	}()

	select {
	case <-closeDone:
		t.Log("Close completed while keepalive was stuck — no deadlock")
	case <-time.After(15 * time.Second):
		t.Fatal("Close deadlocked while keepalive held rg.mu on dead transport")
	}
}

// TestRouteGroupCloseDoesNotHoldMuWhileBroadcasting proves Close() releases
// rg.mu before the close broadcast and the wait for the peer's close packets.
// It held the lock across both (~4s on a dead transport) while
// serveTransportManager — a SINGLE loop dispatching EVERY transport's packets —
// takes rg.mu for each data packet, so one closing group stalled the whole
// visor's packet intake. Here a goroutine takes rg.mu while the close broadcast
// is blocked on a dead transport; it must get it promptly.
func TestRouteGroupCloseDoesNotHoldMuWhileBroadcasting(t *testing.T) {
	rg, conn := createTestRouteGroupWithBlockingTransport(t)

	closeDone := make(chan struct{})
	go func() {
		rg.Close() //nolint:errcheck,gosec
		close(closeDone)
	}()

	// The close packet write is now blocked on the dead transport — exactly the
	// window in which the old code still held rg.mu.
	<-conn.writeCh

	got := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		rg.mu.Lock()
		rg.mu.Unlock() //nolint:staticcheck
		got <- time.Since(start)
	}()

	select {
	case d := <-got:
		t.Logf("rg.mu acquired during close broadcast after %v", d)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("rg.mu still held during the close broadcast: every route group's packet dispatch would stall behind this close")
	}

	select {
	case <-closeDone:
	case <-time.After(15 * time.Second):
		t.Fatal("Close() did not complete")
	}
}

// A group whose peer never sent anything, as after a failed handshake, is
// closed without waiting for a close reply that cannot come.
func TestRouteGroupCloseSkipsWaitWhenPeerNeverAnswered(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)
	require.Zero(t, rg.lastRecv.Load())

	start := time.Now()
	rg.Close() //nolint:errcheck,gosec
	// The broadcast to the blocking transport takes closeRoutineTimeout; the
	// reply wait would add another.
	require.Less(t, time.Since(start), 2*closeRoutineTimeout-closeRoutineTimeout/4)
	select {
	case <-rg.closeDone():
	default:
		t.Fatal("close not marked done")
	}
}

// TestRemoteCloseDoesNotWaitForNetwork handles a close packet on a group whose
// transport is stuck. The packet loop of the whole visor makes this call.
func TestRemoteCloseDoesNotWaitForNetwork(t *testing.T) {
	rg, _ := createTestRouteGroupWithBlockingTransport(t)
	start := time.Now()
	require.NoError(t, rg.handleClosePacket(routing.CloseRequested))
	require.Less(t, time.Since(start), closeRoutineTimeout/4)
	require.True(t, rg.isRemoteClosed())
}
