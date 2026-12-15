package skynet

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

func pipeDial(calls *atomic.Int32, delay time.Duration, err error) DialRemoteFunc {
	return func() (net.Conn, error) {
		calls.Add(1)
		time.Sleep(delay)
		if err != nil {
			return nil, err
		}
		a, b := net.Pipe()
		_ = b.Close() //nolint:errcheck
		return a, nil
	}
}

func TestFallbackDial(t *testing.T) {
	log := logging.MustGetLogger("test")
	var sky, dm atomic.Int32

	f := &FallbackDial{Skynet: pipeDial(&sky, 0, nil), Dmsg: pipeDial(&dm, 0, nil), Wait: time.Second, Backoff: time.Minute, Log: log}
	c, network, err := f.Dial()
	require.NoError(t, err)
	require.Equal(t, TransportSkynet, network)
	_, atPort := c.(PortConn)
	require.False(t, atPort, "a skynet conn still needs the handshake")

	// A skynet route that does not come up in time sends the connection over
	// dmsg, and the next one goes straight to dmsg.
	sky.Store(0)
	f = &FallbackDial{Skynet: pipeDial(&sky, 300*time.Millisecond, nil), Dmsg: pipeDial(&dm, 0, nil), Wait: 50 * time.Millisecond, Backoff: time.Minute, Log: log}
	c, network, err = f.Dial()
	require.NoError(t, err)
	require.Equal(t, TransportDmsg, network)
	_, atPort = c.(PortConn)
	require.True(t, atPort)
	_, network, err = f.Dial()
	require.NoError(t, err)
	require.Equal(t, TransportDmsg, network)
	require.EqualValues(t, 1, sky.Load(), "skynet is skipped during the backoff")

	// The late skynet dial clears the backoff, so skynet is tried again.
	time.Sleep(400 * time.Millisecond)
	f.Wait = time.Second
	_, network, err = f.Dial()
	require.NoError(t, err)
	require.Equal(t, TransportSkynet, network)

	// Both paths failing is an error that names both.
	f = &FallbackDial{Skynet: pipeDial(&sky, 0, errors.New("no route")), Dmsg: pipeDial(&dm, 0, errors.New("no session")), Wait: time.Second, Backoff: time.Minute, Log: log}
	_, _, err = f.Dial()
	require.ErrorContains(t, err, "no route")
	require.ErrorContains(t, err, "no session")
}

func TestParseTransport(t *testing.T) {
	for in, want := range map[string]string{"": "auto", "auto": "auto", "skynet": "skynet", "dmsg": "dmsg"} {
		got, err := ParseTransport(in)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := ParseTransport("tcp")
	require.Error(t, err)
}
