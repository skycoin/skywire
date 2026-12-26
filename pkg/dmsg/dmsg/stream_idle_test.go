package dmsg

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/netutil"
)

// TestBridgeKeepsOneWayStream moves data one way for several idle limits, and
// then expects the bridge to end when nothing moves.
func TestBridgeKeepsOneWayStream(t *testing.T) {
	const idle = 200 * time.Millisecond
	sender, senderSide := net.Pipe()
	receiver, receiverSide := net.Pipe()
	lastMoved := new(atomic.Int64)
	bridged := make(chan struct{})
	go func() {
		defer close(bridged)
		_ = netutil.CopyReadWriteCloser( //nolint:errcheck
			&idleTimeoutConn{rwc: senderSide, timeout: idle, lastMoved: lastMoved},
			&idleTimeoutConn{rwc: receiverSide, timeout: idle, lastMoved: lastMoved})
	}()
	const packets = 30
	go func() {
		for range packets {
			if _, err := sender.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(idle / 6)
		}
	}()
	_, err := io.ReadFull(receiver, make([]byte, packets))
	require.NoError(t, err, "the bridge cut a stream in use")
	select {
	case <-bridged:
	case <-time.After(20 * idle):
		t.Fatal("an idle bridge stayed open")
	}
}

// TestStreamWriteKeepsPendingRead writes while a read waits past its limit.
func TestStreamWriteKeepsPendingRead(t *testing.T) {
	a, b := net.Pipe()
	client, err := yamux.Client(a, nil)
	require.NoError(t, err)
	defer client.Close() //nolint:errcheck
	server, err := yamux.Server(b, nil)
	require.NoError(t, err)
	defer server.Close() //nolint:errcheck
	local, err := client.OpenStream()
	require.NoError(t, err)
	remote, err := server.AcceptStream()
	require.NoError(t, err)

	s := &Stream{yStr: local}
	require.NoError(t, s.readIdleArm(200*time.Millisecond))
	read := make(chan error, 1)
	go func() { _, err := local.Read(make([]byte, 1)); read <- err }()
	s.readIdleExtend() // what Write does after it sent data
	time.Sleep(400 * time.Millisecond)
	_, err = remote.Write([]byte("x"))
	require.NoError(t, err)
	require.NoError(t, <-read)

	// A deadline of the application stands.
	require.NoError(t, s.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	s.readIdleExtend()
	_, err = local.Read(make([]byte, 1))
	require.Error(t, err)
}

// TestClosedPortBlocksOnlyItself records an answer from the peer.
func TestClosedPortBlocksOnlyItself(t *testing.T) {
	ce := &Client{}
	pk, _ := cipher.GenerateKeyPair()
	closed, open := Addr{PK: pk, Port: 1}, Addr{PK: pk, Port: 2}
	blocked := func(addr Addr) bool {
		err, backing := ce.dialFailCheck(addr)
		return backing && err != nil
	}
	ce.dialFailRecord(closed, dialLadderErr(ErrReqNoListener))
	require.True(t, blocked(closed))
	require.False(t, blocked(open))
	ce.dialFailRecord(open, ErrCannotConnectToDelegated)
	require.True(t, blocked(Addr{PK: pk, Port: 3}), "an unreachable peer blocks every port")
}
