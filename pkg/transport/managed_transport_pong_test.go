package transport

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// okTransport is a mock whose Write succeeds and Read blocks, like a half-open link whose
// socket looks alive.
type okTransport struct{ pk1, pk2 cipher.PubKey }

func (o *okTransport) Write(p []byte) (int, error)      { return len(p), nil }
func (o *okTransport) Read([]byte) (int, error)         { select {} }
func (o *okTransport) Close() error                     { return nil }
func (o *okTransport) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (o *okTransport) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (o *okTransport) SetDeadline(time.Time) error      { return nil }
func (o *okTransport) SetReadDeadline(time.Time) error  { return nil }
func (o *okTransport) SetWriteDeadline(time.Time) error { return nil }
func (o *okTransport) LocalPK() cipher.PubKey           { return o.pk1 }
func (o *okTransport) RemotePK() cipher.PubKey          { return o.pk2 }
func (o *okTransport) LocalPort() uint16                { return 0 }
func (o *okTransport) RemotePort() uint16               { return 0 }
func (o *okTransport) LocalRawAddr() net.Addr           { return &net.TCPAddr{} }
func (o *okTransport) RemoteRawAddr() net.Addr          { return &net.TCPAddr{} }
func (o *okTransport) Network() types.Type              { return "test" }

// failWriteTransport is okTransport with failing writes, an asymmetric half-open link.
type failWriteTransport struct{ okTransport }

func (o *failWriteTransport) Write([]byte) (int, error) { return 0, errors.New("i/o timeout") }

func testPong() routing.Packet { return routing.MakeTransportPongPacket(time.Now().UnixNano()) }

// TestManagedTransport_HalfOpenClosesAfterMissedPongs checks that an armed transport closes
// after pongMissThreshold unanswered pings.
func TestManagedTransport_HalfOpenClosesAfterMissedPongs(t *testing.T) {
	mt := NewManagedTransportForTest(&okTransport{})
	mt.handleTransportPong(testPong()) // arm: pongSeen=true, missedPongs=0
	require.False(t, mt.Closed())

	closed := false
	for range pongMissThreshold + 3 {
		mt.tickPing()
		if mt.Closed() {
			closed = true
			break
		}
	}
	assert.True(t, closed, "armed transport with no pongs must close after pongMissThreshold pings")
}

// TestManagedTransport_NeverPongedButReceivingStaysOpen checks that a peer without pong that
// still sends traffic is not reaped.
func TestManagedTransport_NeverPongedButReceivingStaysOpen(t *testing.T) {
	mt := NewManagedTransportForTest(&okTransport{})
	for range pongMissThreshold + 10 {
		mt.lastRecvNanos.Store(time.Now().UnixNano()) // still receiving something
		mt.tickPing()
	}
	assert.False(t, mt.Closed(), "a still-receiving peer that never pongs (old visor) must NOT be reaped")
}

// TestManagedTransport_UnarmedSilenceCloses checks that a never-ponged transport silent for
// unarmedSilenceThreshold is closed.
func TestManagedTransport_UnarmedSilenceCloses(t *testing.T) {
	mt := NewManagedTransportForTest(&okTransport{})
	mt.lastRecvNanos.Store(time.Now().Add(-unarmedSilenceThreshold - time.Minute).UnixNano())
	require.False(t, mt.pongSeen.Load(), "precondition: unarmed")
	mt.tickPing()
	assert.True(t, mt.Closed(), "unarmed transport silent past the threshold must be closed")
}

// TestManagedTransport_HealthyPeerStaysOpen: a peer that keeps answering pings
// resets the miss counter each cycle and is never closed.
func TestManagedTransport_HealthyPeerStaysOpen(t *testing.T) {
	mt := NewManagedTransportForTest(&okTransport{})
	for range pongMissThreshold + 10 {
		mt.tickPing()
		mt.handleTransportPong(testPong())
	}
	assert.False(t, mt.Closed(), "a peer that keeps answering pings must stay open")
}

// TestManagedTransport_UnwritableClosesAfterFailedPings checks that a receive-alive,
// write-dead transport closes after pongMissThreshold failed pings.
func TestManagedTransport_UnwritableClosesAfterFailedPings(t *testing.T) {
	mt := NewManagedTransportForTest(&failWriteTransport{})
	require.False(t, mt.pongSeen.Load(), "precondition: never armed")

	closed := false
	for range pongMissThreshold + 3 {
		mt.lastRecvNanos.Store(time.Now().UnixNano()) // still receiving — unarmed-silence must NOT be the reason
		mt.tickPing()
		if mt.Closed() {
			closed = true
			break
		}
	}
	assert.True(t, closed, "unwritable transport must close after pongMissThreshold failed ping writes")
}

// TestManagedTransport_TransientWriteFailureRecovers checks that one failed write followed by
// a success does not reap.
func TestManagedTransport_TransientWriteFailureRecovers(t *testing.T) {
	mt := NewManagedTransportForTest(&okTransport{})
	// Simulate a couple of failures short of the threshold, then a success.
	mt.pingWriteFails.Store(pongMissThreshold - 1)
	mt.tickPing() // okTransport.Write succeeds → pingWriteFails resets to 0
	assert.Equal(t, int64(0), mt.pingWriteFails.Load(), "a successful write must reset the failure counter")
	assert.False(t, mt.Closed(), "a recovered transport must stay open")
}
