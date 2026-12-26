package transport

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport/network"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// closeListener is a client whose Close ends its listener, as the real ones do.
type closeListener struct {
	*fakeClient
	lis *oneShotListener
}

func (c *closeListener) Listen(uint16) (network.Listener, error) { return c.lis, nil }
func (c *closeListener) Close() error                            { return c.lis.Close() }

func managerClosesWithin(t *testing.T, tm *Manager, limit time.Duration) {
	t.Helper()
	closed := make(chan struct{})
	go func() { tm.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(limit):
		t.Fatal("Manager.Close did not return")
	}
}

// TestManagerCloseReturns closes a serving manager while a peer sits in the
// handshake and while others keep taking the manager's lock.
func TestManagerCloseReturns(t *testing.T) {
	tm := newTestManager(t)
	tm.Conf.LogStore = InMemoryTransportLogStore()
	const nw = types.STCPR
	lis := &oneShotListener{ch: make(chan network.Transport, 2), pk: tm.Conf.PubKey, nw: nw}
	client := &closeListener{&fakeClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: nw}, lis}
	tm.mx.Lock()
	tm.netClients[nw] = client
	tm.mx.Unlock()
	tm.Serve(context.Background())
	tm.runClient(context.Background(), nw)

	for range 2 {
		lis.ch <- newBlockingTransport(tm.Conf.PubKey, mustPK(t))
	}
	require.Eventually(t, func() bool { return tm.TransportCount() == 2 }, 2*time.Second, 5*time.Millisecond,
		"the second peer must not wait for the silent first one")

	stop := make(chan struct{})
	defer close(stop)
	for range 4 {
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
					tm.cleanupTransports()
					tm.pingDueTransports(0)
					time.Sleep(100 * time.Microsecond) // js has one thread
				}
			}
		}()
	}
	reader := make(chan error, 1)
	go func() { _, err := tm.ReadPacket(); reader <- err }()

	managerClosesWithin(t, tm, 5*time.Second)
	managerClosesWithin(t, tm, time.Second)
	require.ErrorIs(t, <-reader, ErrNotServing)

	_, err := tm.SaveTransport(context.Background(), mustPK(t), nw, LabelUser)
	require.ErrorIs(t, err, io.ErrClosedPipe)
}

// TestDialDuringCloseIsDropped lets a dial finish after Close has started.
func TestDialDuringCloseIsDropped(t *testing.T) {
	tm := newTestManager(t)
	tm.Conf.LogStore = InMemoryTransportLogStore()
	const nw = types.STCPR
	tp := newBlockingTransport(tm.Conf.PubKey, tm.Conf.PubKey)
	client := &dialingClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: nw, tp: tp}
	tm.mx.Lock()
	tm.netClients[nw] = client
	tm.mx.Unlock()
	tm.Close()
	id := tm.tpIDFromPK(tm.Conf.PubKey, nw)
	_, err := tm.dialAndSave(context.Background(), tm.Conf.PubKey, nw, LabelUser, SaveTransportOptions{}, id)
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.Zero(t, tm.TransportCount())
	require.True(t, tp.isClosed(), "the dialed connection must be closed")
}

// TestFailedSettlementLeavesNoTransport covers an inbound and an outbound
// handshake that ends in an error.
func TestFailedSettlementLeavesNoTransport(t *testing.T) {
	tm := newTestManager(t)
	tm.Conf.LogStore = InMemoryTransportLogStore()
	const nw = types.STCPR
	peer := mustPK(t)
	dialed := newBlockingTransport(tm.Conf.PubKey, peer)
	tm.mx.Lock()
	tm.netClients[nw] = &dialingClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: nw, tp: dialed}
	tm.mx.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	inbound := newBlockingTransport(tm.Conf.PubKey, peer)
	require.Error(t, tm.settleInbound(ctx, inbound))
	require.True(t, inbound.isClosed())
	tm.cleanupTransports()
	require.Zero(t, tm.TransportCount(), "a transport without a connection stayed in the map")

	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := tm.SaveTransport(ctx, peer, nw, LabelUser)
	require.Error(t, err)
	require.True(t, dialed.isClosed(), "the dialed connection leaked")
}

// TestAcceptKeepsCurrentConnUsable checks that a new inbound connection which
// stays silent does not hold up the connection in use.
func TestAcceptKeepsCurrentConnUsable(t *testing.T) {
	tm := newTestManager(t)
	tm.Conf.LogStore = InMemoryTransportLogStore()
	const nw = types.STCPR
	tm.netClients[nw] = &fakeClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: nw}
	peer := mustPK(t)
	silent := newBlockingTransport(tm.Conf.PubKey, peer)
	mTp, created, err := tm.prepareAccept(silent)
	require.NoError(t, err)
	require.True(t, created)
	ctx, cancel := context.WithCancel(context.Background())
	accepted := make(chan error, 1)
	go func() { accepted <- mTp.accept(ctx, silent, nil) }()
	time.Sleep(50 * time.Millisecond)

	free := make(chan struct{})
	go func() { mTp.getUnderlying(); close(free) }()
	select {
	case <-free:
	case <-time.After(time.Second):
		t.Fatal("a silent peer holds the transport's lock")
	}
	cancel()
	require.Error(t, <-accepted)
	mTp.closeWithoutDeregister()
}

// cutTransport writes only the first bytes of each packet.
type cutTransport struct {
	*blockingTransport
}

func (c *cutTransport) Write([]byte) (int, error) { return 4, io.ErrShortWrite }

func TestCutPacketClosesConn(t *testing.T) {
	tm := newTestManager(t)
	tm.Conf.LogStore = InMemoryTransportLogStore()
	const nw = types.STCPR
	tm.netClients[nw] = &fakeClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: nw}
	tp := &cutTransport{newBlockingTransport(tm.Conf.PubKey, mustPK(t))}
	mTp, _, err := tm.prepareAccept(tp)
	require.NoError(t, err)
	defer mTp.closeWithoutDeregister()
	n, err := mTp.writeLocked(context.Background(), tp, make(routing.Packet, 100))
	require.Equal(t, 4, n)
	require.Error(t, err)
	require.True(t, tp.isClosed())
}

func (t *blockingTransport) isClosed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}
