// Package dmsg pkg/dmsg/dmsg/session_ping_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestSessionPing_YamuxStreamRoundTrip checks Ping does a real stream round-trip and does
// not fail a healthy yamux session.
func TestSessionPing_YamuxStreamRoundTrip(t *testing.T) {
	dc := disc.NewMock(0)

	pkSrv, skSrv := GenKeyPair(t, "server")
	srv := NewServer(pkSrv, skSrv, dc, &ServerConfig{MaxSessions: 10, UpdateInterval: 0}, nil)
	srv.SetLogger(logging.MustGetLogger("server"))
	lisSrv, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(lisSrv, "") }() //nolint:errcheck

	pkA, skA := GenKeyPair(t, "client A")
	clientA := NewClient(pkA, skA, dc, DefaultConfig()) // default protocol => yamux
	clientA.SetLogger(logging.MustGetLogger("client_A"))
	go clientA.Serve(context.Background())
	t.Cleanup(func() {
		_ = clientA.Close() //nolint:errcheck
		_ = srv.Close()     //nolint:errcheck
	})

	require.Eventually(t, func() bool {
		return clientA.SessionCount() > 0
	}, 10*time.Second, 200*time.Millisecond, "client failed to connect to dmsg server")

	sessions := clientA.allClientSessions(clientA.porter)
	require.NotEmpty(t, sessions, "expected at least one client session")

	// NoError proves the round-trip. RTT may be 0 on Windows' coarse clock, so only require it
	// non-negative.
	rtt, err := sessions[0].Ping()
	require.NoError(t, err, "yamux stream-level ping must succeed on a healthy session")
	assert.GreaterOrEqual(t, int64(rtt), int64(0), "ping round-trip time must be non-negative")
}
