// Guards the outbound re-register nudge (#4122), without which a dial-only visor stays
// unroutable until the 90s ticker.
package transport

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// blockingTransport blocks Read until Close, so a saved transport keeps serving and no
// deletion publish muddies the test.
type blockingTransport struct {
	done     chan struct{}
	once     sync.Once
	lpk, rpk cipher.PubKey
	nw       types.Type
}

func newBlockingTransport(lpk, rpk cipher.PubKey) *blockingTransport {
	return &blockingTransport{done: make(chan struct{}), lpk: lpk, rpk: rpk, nw: types.STCPR}
}

func (t *blockingTransport) Read([]byte) (int, error) {
	<-t.done // block until closed, then report EOF
	return 0, io.EOF
}
func (t *blockingTransport) Write(p []byte) (int, error) {
	select {
	case <-t.done:
		return 0, net.ErrClosed
	default:
		return len(p), nil
	}
}
func (t *blockingTransport) Close() error {
	t.once.Do(func() { close(t.done) })
	return nil
}
func (t *blockingTransport) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (t *blockingTransport) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (t *blockingTransport) SetDeadline(time.Time) error      { return nil }
func (t *blockingTransport) SetReadDeadline(time.Time) error  { return nil }
func (t *blockingTransport) SetWriteDeadline(time.Time) error { return nil }
func (t *blockingTransport) LocalPK() cipher.PubKey           { return t.lpk }
func (t *blockingTransport) RemotePK() cipher.PubKey          { return t.rpk }
func (t *blockingTransport) LocalPort() uint16                { return 0 }
func (t *blockingTransport) RemotePort() uint16               { return 0 }
func (t *blockingTransport) LocalRawAddr() net.Addr           { return &net.TCPAddr{} }
func (t *blockingTransport) RemoteRawAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5000}
}
func (t *blockingTransport) Network() types.Type { return t.nw }

// dialingClient always dials successfully. With SaveTransportNoRegister there is no
// handshake, so this drives the whole outbound path.
type dialingClient struct {
	pk  cipher.PubKey
	sk  cipher.SecKey
	typ types.Type
	tp  network.Transport
}

func (c *dialingClient) Dial(context.Context, cipher.PubKey, uint16) (network.Transport, error) {
	return c.tp, nil
}
func (c *dialingClient) Start() error { return nil }
func (c *dialingClient) Listen(uint16) (network.Listener, error) {
	return nil, io.ErrClosedPipe
}
func (c *dialingClient) LocalAddr() (net.Addr, error) { return &net.TCPAddr{}, nil }
func (c *dialingClient) PK() cipher.PubKey            { return c.pk }
func (c *dialingClient) SK() cipher.SecKey            { return c.sk }
func (c *dialingClient) Close() error                 { return nil }
func (c *dialingClient) Type() types.Type             { return c.typ }

// nudgeLeafPub records tp-list publishes and signals on tpListCh the first time
// the snapshot leaf (tpdListPath) is Put — the observable effect of the nudge.
type nudgeLeafPub struct {
	mu       sync.Mutex
	putPaths []string
	tpListCh chan struct{}
}

func newNudgeLeafPub() *nudgeLeafPub {
	return &nudgeLeafPub{tpListCh: make(chan struct{}, 1)}
}

func (p *nudgeLeafPub) Put(path string, _ []byte) error {
	p.mu.Lock()
	p.putPaths = append(p.putPaths, path)
	p.mu.Unlock()
	if path == tpdListPath {
		select {
		case p.tpListCh <- struct{}{}:
		default:
		}
	}
	return nil
}
func (p *nudgeLeafPub) Delete(string) error { return nil }

// TestOutboundSaveNudgesReRegister checks that an outbound SaveTransport publishes the
// tp-list promptly, not only on the 90s ticker (#4122).
func TestOutboundSaveNudgesReRegister(t *testing.T) {
	tm := newTestManager(t)
	// saveTransportInternal builds the ManagedTransport with tm.Conf.LogStore;
	// the bare test manager has none, so give it an in-memory store.
	tm.Conf.LogStore = InMemoryTransportLogStore()

	const nw = types.STCPR
	client := &dialingClient{
		pk:  tm.Conf.PubKey,
		sk:  tm.Conf.SecKey,
		typ: nw,
		tp:  newBlockingTransport(tm.Conf.PubKey, mustPK(t)),
	}
	tm.mx.Lock()
	tm.netClients[nw] = client
	tm.mx.Unlock()

	// Install the CXO leaf publisher so re-registration takes the CXO snapshot
	// path (publishTPDList) instead of the HTTP fallback.
	pub := newNudgeLeafPub()
	tm.SetTPDLeafPublisher(pub)

	// Start the background loops. Teardown cancels ctx and closes the transport, but skips
	// tm.Close(), which can wedge as it waits while holding tm.mx.
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		if err := client.tp.Close(); err != nil {
			t.Logf("client.tp.Close: %v", err)
		}
	}()
	tm.Serve(ctx)

	// Dial out with NoRegister, which needs no live TPD but runs the real outbound path and its
	// nudge.
	remote := mustPK(t)
	mTp, err := tm.SaveTransportNoRegister(ctx, remote, nw, LabelUser)
	require.NoError(t, err)
	require.NotNil(t, mTp)

	// A tp-list Put within 10s proves the nudge fired, given the ~5s debounce (#4122).
	select {
	case <-pub.tpListCh:
		// success: prompt snapshot publish triggered by the outbound nudge.
	case <-time.After(10 * time.Second):
		t.Fatal("no tp-list snapshot published within 10s of an outbound SaveTransport: " +
			"the re-register nudge did not fire (regression of #4122; before the fix a " +
			"dial-only visor waited the full 90s re-register ticker)")
	}

	// The published leaf must be the transport-list snapshot path.
	pub.mu.Lock()
	defer pub.mu.Unlock()
	require.Contains(t, pub.putPaths, tpdListPath)
}
