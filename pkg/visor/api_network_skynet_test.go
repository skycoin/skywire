package visor

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// skynetPipeConn is one end of a net.Pipe that reports skynet addresses, as
// appnet.WrapConn needs.
type skynetPipeConn struct {
	net.Conn
	local, remote appnet.Addr
}

func (c skynetPipeConn) LocalAddr() net.Addr  { return c.local }
func (c skynetPipeConn) RemoteAddr() net.Addr { return c.remote }

// skynetPipeNetworker dials by handing out the client end of a pipe whose
// server end runs forwardingServerFake.
type skynetPipeNetworker struct {
	appnet.Networker
	t      *testing.T
	local  appnet.Addr
	served chan clientMsg
}

func (n skynetPipeNetworker) DialContext(_ context.Context, addr appnet.Addr) (net.Conn, error) {
	client, server := net.Pipe()
	go forwardingServerFake(n.t, server, n.served)
	return skynetPipeConn{Conn: client, local: n.local, remote: addr}, nil
}

func (n skynetPipeNetworker) Dial(addr appnet.Addr) (net.Conn, error) {
	return n.DialContext(context.Background(), addr)
}

// forwardingServerFake speaks the server side of the SkyForwardingServerPort
// handshake the way init_services.go does: a ready byte, then the reply. The
// ready byte is written aside because a pipe, unlike a route, has no buffer.
func forwardingServerFake(t *testing.T, conn net.Conn, served chan<- clientMsg) {
	go func() { _, _ = conn.Write([]byte{0x00}) }() //nolint:errcheck
	var msg clientMsg
	if err := json.NewDecoder(conn).Decode(&msg); err != nil {
		return // the client gave up, and the test reports why
	}
	served <- msg
	reply, err := json.Marshal(serverReply{})
	if err != nil {
		t.Errorf("marshal reply: %v", err)
		return
	}
	if _, err := conn.Write(reply); err != nil {
		t.Errorf("write reply: %v", err)
	}
	_, _ = io.Copy(io.Discard, conn) //nolint:errcheck
}

// TestConnectRawTCPSkynetReadsReadyByte checks that the hypervisor's skynet
// connect consumes the server's ready byte before parsing the JSON reply.
func TestConnectRawTCPSkynetReadsReadyByte(t *testing.T) {
	localPK, _ := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair()
	served := make(chan clientMsg, 1)
	networker := skynetPipeNetworker{t: t, local: appnet.Addr{Net: appnet.TypeSkynet, PubKey: localPK, Port: routing.Port(1)}, served: served}
	previous, previousErr := appnet.ResolveNetworker(appnet.TypeSkynet)
	if err := appnet.AddNetworker(appnet.TypeSkynet, networker); err != nil {
		t.Fatal(err)
	}
	// The fake must not outlive the test. A later visor's skynet mirrors
	// would bind on it and call its nil Listen methods.
	t.Cleanup(func() {
		if previousErr != nil {
			appnet.RemoveNetworker(appnet.TypeSkynet)
			return
		}
		_ = appnet.AddNetworker(appnet.TypeSkynet, previous) //nolint:errcheck
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	localPort := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	v := &Visor{log: logging.MustGetLogger("connect_raw_tcp_skynet_test")}
	id, err := v.ConnectRawTCP("skynet", remotePK, 5009, localPort)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = v.DisconnectRawTCP(id) }) //nolint:errcheck
	if msg := <-served; msg.Port != 5009 {
		t.Fatalf("server was asked for port %d, want 5009", msg.Port)
	}
}
