//go:build !(js && wasm)

package network

import (
	"bytes"
	"context"
	"io"
	"net"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	kcp "github.com/0magnet/kcp-go/v5"
	"github.com/AudriusButkevicius/pfilter"
	mock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
)

// kcp-go v5.6 panicked building batch IO on a pfilter conn, which has
// ReadMsgUDP but is not a net.Conn.
func TestKCPOverPacketFilter(t *testing.T) {
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	filter := pfilter.NewPacketFilter(udp)
	filter.Start()
	defer udp.Close() //nolint:errcheck

	sess, err := kcp.NewConn("127.0.0.1:9", nil, 0, 0, plainPacketConn(filter.NewConn(10, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_ = sess.Close() //nolint:errcheck

	l, err := kcp.ServeConn(nil, 0, 0, plainPacketConn(filter.NewConn(20, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close() //nolint:errcheck
}

// A dialed session and a listener get their packets from the filter's read
// goroutine.
func TestKCPDialOverPacketFilterPushes(t *testing.T) {
	srv, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close() //nolint:errcheck
	srvFilter := pfilter.NewPacketFilter(srv)
	l, err := kcp.ServeConn(nil, 0, 0, pushPacketConn(srvFilter.NewConn(20, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srvFilter.Start()
	defer l.Close() //nolint:errcheck
	go func() {
		c, err := l.AcceptKCP()
		if err != nil {
			return
		}
		_, _ = io.Copy(c, c) //nolint:errcheck
	}()

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close() //nolint:errcheck
	filter := pfilter.NewPacketFilter(udp)
	conn := pushPacketConn(filter.NewConn(10, nil))
	filter.Start()
	if _, ok := conn.(kcp.PacketPusher); !ok {
		t.Fatal("dial conn hides the packet receiver")
	}

	sess, err := kcp.NewConn(srv.LocalAddr().String(), nil, 0, 0, conn)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close() //nolint:errcheck
	if _, err := sess.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	_ = sess.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	buf := make([]byte, 5)
	if _, err := io.ReadFull(sess, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo %q, %v", buf, err)
	}
}

// TestSudphDialReleasesFilterConn dials, closes, and expects the packet filter
// to hold no conn of that dial.
func TestSudphDialReleasesFilterConn(t *testing.T) {
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close() //nolint:errcheck
	filter := pfilter.NewPacketFilter(udp)
	filter.Start()
	c := &sudphClient{resolvedClient: &resolvedClient{genericClient: &genericClient{}}, filter: filter}
	for range 3 {
		conn, err := c.dial("127.0.0.1:9")
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if n := reflect.ValueOf(filter).Elem().FieldByName("conns").Len(); n != 0 {
		t.Fatalf("%d conns left in the packet filter", n)
	}
}

// TestSudphDialTriesTheNextAddress: a peer whose first address never answers
// is reached at the next one.
func TestSudphDialTriesTheNextAddress(t *testing.T) {
	srv, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer srv.Close() //nolint:errcheck
	srvFilter := pfilter.NewPacketFilter(srv)
	l, err := kcp.ServeConn(nil, 0, 0, pushPacketConn(srvFilter.NewConn(20, nil)))
	require.NoError(t, err)
	srvFilter.Start()
	defer l.Close() //nolint:errcheck

	_, port, err := net.SplitHostPort(srv.LocalAddr().String())
	require.NoError(t, err)
	silent, err := net.ListenPacket("udp", net.JoinHostPort("127.0.0.2", port))
	if err != nil {
		t.Skipf("no second loopback address, as on macOS: %v", err)
	}
	defer silent.Close() //nolint:errcheck

	server := newTestSudph(t, &addrresolver.MockAPIClient{})
	go func() {
		conn, err := l.AcceptKCP()
		if err != nil {
			return
		}
		hs := handshake.ResponderHandshake(func(handshake.Frame2) error { return nil })
		_, _ = server.wrapTransport(conn, hs, false, func() {}) //nolint:errcheck
	}()

	ar := &addrresolver.MockAPIClient{}
	ar.On("LocalPublicIP").Return("")
	ar.On("Resolve", mock.Anything, mock.Anything, mock.Anything).Return(addrresolver.VisorData{
		RemoteAddr:     srv.LocalAddr().String(),
		Local:          true,
		LocalAddresses: addrresolver.LocalAddresses{Port: port, Addresses: []string{"127.0.0.2"}},
	}, nil)
	c := newTestSudph(t, ar)
	c.packetListener, err = net.ListenPacket("udp", "0.0.0.0:0")
	require.NoError(t, err)
	defer c.packetListener.Close() //nolint:errcheck
	c.filter = pfilter.NewPacketFilter(c.packetListener)
	c.filter.Start()

	tp, err := c.Dial(context.Background(), server.PK(), 1)
	require.NoError(t, err)
	require.Equal(t, server.PK(), tp.RemotePK())
	require.NoError(t, tp.Close())
}

// lossyPacketConn drops every tenth packet it writes and delays the rest.
type lossyPacketConn struct {
	net.PacketConn
	written atomic.Uint32
}

func (c *lossyPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	if c.written.Add(1)%10 != 0 {
		p := bytes.Clone(b)
		time.AfterFunc(5*time.Millisecond, func() {
			_, _ = c.PacketConn.WriteTo(p, addr) //nolint:errcheck
		})
	}
	return len(b), nil
}

// TestSudphSessionTunedCrossesALossyPath sends more than one window over a path that
// loses packets. Accept returns the plain session, which the link stats need.
func TestSudphSessionTunedCrossesALossyPath(t *testing.T) {
	srv, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	l, err := kcp.ServeConn(nil, 0, 0, srv)
	require.NoError(t, err)
	lis := sudphListener{l}
	defer lis.Close() //nolint:errcheck

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	sess, err := kcp.NewConn4(7, srv.LocalAddr(), nil, 0, 0, true, &lossyPacketConn{PacketConn: udp})
	require.NoError(t, err)
	defer sess.Close() //nolint:errcheck
	sudphSessionTune(sess)

	sent := make([]byte, 3<<20)
	for i := range sent {
		sent[i] = byte(i >> 8)
	}
	go func() { _, _ = sess.Write(sent) }() //nolint:errcheck

	conn, err := lis.Accept()
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	require.IsType(t, &kcp.UDPSession{}, conn)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(30*time.Second)))
	got := make([]byte, len(sent))
	_, err = io.ReadFull(conn, got)
	require.NoError(t, err)
	require.True(t, bytes.Equal(sent, got))
}
