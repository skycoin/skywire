//go:build !tinygo && !(js && wasm)

package network

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

func TestUDPDemuxForgetsSilentSources(t *testing.T) {
	d := &udpDemux{srcs: make(map[string]*pinnedSource)}
	kcp := []byte{0, 0, 0, 0, kcpCmdMin}
	source := func(i int) net.Addr { return &net.UDPAddr{IP: net.IPv4(10, 0, byte(i>>8), byte(i)), Port: 1} } //nolint:gosec
	for i := range sourcesSweepAt {
		_, ok := d.route(source(i), kcp)
		require.True(t, ok)
	}
	for i, s := range d.srcs {
		if i != source(7).String() {
			s.lastSeen = time.Now().Add(-2 * sourceIdleMax)
		}
	}
	d.swept = time.Time{}
	proto, ok := d.route(source(sourcesSweepAt), kcp)
	require.True(t, ok)
	require.Equal(t, protoSUDPH, proto)
	require.Len(t, d.srcs, 2)
	proto, ok = d.route(source(7), []byte{0x40})
	require.True(t, ok, "a known source needs no second look")
	require.Equal(t, protoSUDPH, proto)
}

func TestListenerCloseEndsAcceptAndIntroduce(t *testing.T) {
	for range 200 {
		l := newListener(dmsg.Addr{}, func() {}, types.STCPR)
		near, far := net.Pipe()
		introduced := make(chan struct{})
		go func() {
			l.introduce(&transport{Conn: near}) //nolint:errcheck,gosec
			close(introduced)
		}()
		require.NoError(t, l.Close())
		<-introduced
		_, err := l.AcceptTransport()
		require.ErrorIs(t, err, io.ErrClosedPipe)
		_ = far.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck // fails on a closed pipe
		_, err = far.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF, "the transport must not stay open")
	}
}

func TestHandshakeFrameHasALimit(t *testing.T) {
	near, far := net.Pipe()
	defer near.Close() //nolint:errcheck
	go func() {
		defer far.Close() //nolint:errcheck
		if _, err := io.CopyN(io.Discard, far, int64(len(handshake.Message))); err != nil {
			return
		}
		if _, err := io.WriteString(far, `{"Nonce":"`); err != nil {
			return
		}
		for range 1024 {
			if _, err := io.WriteString(far, strings.Repeat("a", 1024)); err != nil {
				return
			}
		}
	}()
	hs := handshake.InitiatorHandshake([32]byte{1}, dmsg.Addr{}, dmsg.Addr{})
	_, _, err := hs(near, time.Now().Add(5*time.Second))
	require.ErrorContains(t, err, io.ErrUnexpectedEOF.Error())
}
