// Package dmsg pkg/dmsg/dmsg/serve_unified_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestServeWithWS_RawAndWSOnOnePort checks TCP and WS clients share one listener and a
// stream bridges between them.
func TestServeWithWS_RawAndWSOnOnePort(t *testing.T) {
	dc := disc.NewMock(0)
	const maxSessions = 10

	pkSrv, skSrv := GenKeyPair(t, "server")
	srv := NewServer(pkSrv, skSrv, dc, &ServerConfig{MaxSessions: maxSessions, UpdateInterval: 0}, nil)
	srv.SetLogger(logging.MustGetLogger("unified_server"))

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tcpAddr := lis.Addr().String()
	wsURL := "ws://" + tcpAddr + wsPath

	// Post the entry before ServeWithWS, or its self-registration races for sequence 0 and
	// flakes.
	srvEntry := disc.NewServerEntry(pkSrv, 0, tcpAddr, maxSessions)
	srvEntry.Server.AddressWS = wsURL
	require.NoError(t, srvEntry.Sign(skSrv))
	require.NoError(t, dc.PostEntry(context.Background(), srvEntry))

	chSrv := make(chan error, 1)
	go func() { chSrv <- srv.ServeWithWS(lis, tcpAddr, wsURL) }()

	// Raw-TCP client (default carrier).
	pkA, skA := GenKeyPair(t, "tcp client")
	clientA := NewClient(pkA, skA, dc, DefaultConfig())
	clientA.SetLogger(logging.MustGetLogger("tcp_client"))
	go clientA.Serve(context.Background())

	// WS client (CarrierWS → dials the AddressWS over WebSocket).
	wsConf := DefaultConfig()
	wsConf.Carriers = []string{CarrierWS}
	pkB, skB := GenKeyPair(t, "ws client")
	clientB := NewClient(pkB, skB, dc, wsConf)
	clientB.SetLogger(logging.MustGetLogger("ws_client"))
	go clientB.Serve(context.Background())

	// Poll the per-server session, since a fresh one can drop and re-dial.
	require.Eventually(t, func() bool {
		_, okA := clientA.Session(pkSrv)
		_, okB := clientB.Session(pkSrv)
		return okA && okB
	}, 15*time.Second, 200*time.Millisecond, "raw + WS clients failed to hold a session to the same unified server")

	// Bridge a stream from the TCP client to the WS client THROUGH the one server.
	const port = 8080
	lisB, err := clientB.Listen(port)
	require.NoError(t, err)
	defer lisB.Close() //nolint:errcheck

	// Retry the dial, since pkB's entry may not have delegated servers yet (error 103) or the
	// session may re-dial.
	var connA *Stream
	require.Eventually(t, func() bool {
		var derr error
		connA, derr = clientA.DialStream(context.TODO(), Addr{PK: pkB, Port: port})
		return derr == nil
	}, 15*time.Second, 200*time.Millisecond, "DialStream A->B never succeeded (pkB discovery-entry propagation)")
	defer connA.Close() //nolint:errcheck

	connB, err := lisB.Accept()
	require.NoError(t, err)
	defer connB.Close() //nolint:errcheck

	payload := cipher.RandByte(2048)
	go func() { _, _ = connA.Write(payload) }() //nolint:errcheck
	got := make([]byte, len(payload))
	_, err = io.ReadFull(connB, got)
	require.NoError(t, err)
	require.Equal(t, payload, got, "payload mismatch over the TCP↔WS bridge through one unified port")

	require.NoError(t, clientA.Close())
	require.NoError(t, clientB.Close())
	require.NoError(t, srv.Close())
}
