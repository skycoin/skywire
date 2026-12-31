// Package skysocks pkg/skysocks/speed_probe_exit_test.go c4-app-proxy
package skysocks

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"
)

func speedProbeRequest(version byte, size uint32) []byte {
	return binary.BigEndian.AppendUint32(append(speedProbeMagic[:], version), size)
}

// speedProbeSession is a client's session to a running exit.
func speedProbeSession(t *testing.T) *yamux.Session {
	t.Helper()
	srv, err := NewServer(nil, nil)
	require.NoError(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go srv.Serve(l)                       //nolint:errcheck // it ends with the test
	t.Cleanup(func() { _ = srv.Close() }) //nolint:errcheck
	conn, err := net.Dial("tcp", l.Addr().String())
	require.NoError(t, err)
	session, err := yamux.Client(conn, yamux.DefaultConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() }) //nolint:errcheck
	return session
}

func speedProbeOpen(t *testing.T, session *yamux.Session, request []byte) net.Conn {
	t.Helper()
	stream, err := session.Open()
	require.NoError(t, err)
	require.NoError(t, stream.SetDeadline(time.Now().Add(10*time.Second)))
	_, err = stream.Write(request)
	require.NoError(t, err)
	return stream
}

func TestSpeedProbeExitSendsTheSize(t *testing.T) {
	session := speedProbeSession(t)
	for _, size := range []uint32{0, 1, 100_000, speedProbeBytesMax} {
		answer, err := io.ReadAll(speedProbeOpen(t, session, speedProbeRequest(speedProbeVersion, size)))
		require.NoError(t, err)
		require.Len(t, answer, int(size)+1)
		require.EqualValues(t, speedProbeOK, answer[0])
	}
}

func TestSpeedProbeExitRefuses(t *testing.T) {
	session := speedProbeSession(t)
	wrong := speedProbeRequest(speedProbeVersion, 10)
	wrong[2] = 'X'
	for name, request := range map[string][]byte{
		"too large":     speedProbeRequest(speedProbeVersion, speedProbeBytesMax+1),
		"other version": speedProbeRequest(speedProbeVersion+1, 10),
		"other magic":   wrong,
	} {
		answer, err := io.ReadAll(speedProbeOpen(t, session, request))
		require.NoError(t, err, name)
		require.Equal(t, []byte{speedProbeRefused}, answer, name)
	}
}

// The client does not read, so the first probe still runs when the second one asks.
func TestSpeedProbeExitRunsOnePerSession(t *testing.T) {
	session := speedProbeSession(t)
	first := speedProbeOpen(t, session, speedProbeRequest(speedProbeVersion, speedProbeBytesMax))
	var status [1]byte
	_, err := io.ReadFull(first, status[:])
	require.NoError(t, err)
	answer, err := io.ReadAll(speedProbeOpen(t, session, speedProbeRequest(speedProbeVersion, 10)))
	require.NoError(t, err)
	require.Equal(t, []byte{speedProbeRefused}, answer)
	n, err := io.Copy(io.Discard, first)
	require.NoError(t, err)
	require.EqualValues(t, speedProbeBytesMax, n)
	require.Eventually(t, func() bool {
		answer, err := io.ReadAll(speedProbeOpen(t, session, speedProbeRequest(speedProbeVersion, 10)))
		return err == nil && len(answer) == 11
	}, 5*time.Second, 10*time.Millisecond)
}
