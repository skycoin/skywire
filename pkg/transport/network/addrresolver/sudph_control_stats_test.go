package addrresolver

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

func TestSUDPHControlCounters(t *testing.T) {
	var s sudphControlCounters
	s.connectFailed()
	s.opened()
	s.ended(sudphEndNoEcho)
	s.opened()
	// Backdate the open: a coarse clock (Windows) can read zero age right after it.
	s.openedAt = s.openedAt.Add(-time.Second)

	got := s.snapshot()
	require.Equal(t, uint64(2), got.Sessions)
	require.Equal(t, uint64(1), got.ConnectFailures)
	require.Equal(t, map[string]uint64{sudphEndNoEcho: 1}, got.Ends)
	require.Equal(t, sudphEndNoEcho, got.LastEnd)
	require.False(t, got.LastEndAt.IsZero())
	require.Positive(t, got.CurrentSessionAge)
}

func TestSUDPHControlReadEndReason(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close() //nolint:errcheck
	require.NoError(t, c1.SetReadDeadline(time.Now().Add(-time.Second)))
	_, err := c1.Read(make([]byte, 1))
	require.Equal(t, sudphEndNoEcho, sudphReadEndReason(err))
	require.Equal(t, sudphEndReadError, sudphReadEndReason(errors.New("closed")))
}

func TestServeSUDPHConnCountsTheEndOnce(t *testing.T) {
	c := &httpClient{closed: make(chan struct{}), log: logging.MustGetLogger("test")}
	client, server := net.Pipe()
	_ = server.Close() //nolint:errcheck

	c.sudphStats.opened()
	c.serveSUDPHConn(client, make(chan RemoteVisor, 1))

	got := c.SUDPHControlStats()
	var total uint64
	for _, n := range got.Ends {
		total += n
	}
	require.Equal(t, uint64(1), total, "one session, one end: %v", got.Ends)
	require.Zero(t, got.CurrentSessionAge)
}
