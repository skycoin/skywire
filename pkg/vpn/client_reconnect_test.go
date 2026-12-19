// Package vpn pkg/vpn/client_reconnect_test.go c3-app-vpn
package vpn

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/netutil"
)

// script answers each serve call with the next error and closes the client
// when it runs out.
func script(c *Client, calls *int, errs ...error) func() error {
	return func() error {
		*calls++
		if *calls > len(errs) {
			c.Close()
			return errors.New("client got closed")
		}
		return errs[*calls-1]
	}
}

// A dropped session is dialed again for as long as the client runs, also when
// the dials fail with errors that end a first connection. Returning would
// remove the TUN, and the killswitch with it.
func TestServeSessionsRedialsAfterSession(t *testing.T) {
	c := NewClientEmbedded(ClientConfig{Killswitch: true})
	var calls int
	err := c.serveSessions(script(c, &calls,
		errSessionEnded, errNoTransportFound, errErrServerOffline, errTimeout, errTimeout,
		errTimeout, errTimeout, errSessionEnded, errHandshakeNoFreeIPs), time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, 10, calls)
}

func TestServeSessionsFirstConnection(t *testing.T) {
	t.Run("gives up on a final error", func(t *testing.T) {
		c := NewClientEmbedded(ClientConfig{})
		var calls int
		err := c.serveSessions(script(c, &calls, errHandshakeStatusForbidden), time.Millisecond)
		require.ErrorIs(t, err, errHandshakeStatusForbidden)
		require.Equal(t, 1, calls)
	})
	t.Run("gives up after three tries", func(t *testing.T) {
		c := NewClientEmbedded(ClientConfig{})
		var calls int
		err := c.serveSessions(script(c, &calls, errTimeout, errTimeout, errTimeout, errTimeout), time.Millisecond)
		require.ErrorIs(t, err, netutil.ErrMaximumRetriesReached)
		require.Equal(t, maxFirstDials, calls)
	})
}

// Close ends the wait between two dials.
func TestServeSessionsCloseDuringBackoff(t *testing.T) {
	c := NewClientEmbedded(ClientConfig{})
	done := make(chan error, 1)
	go func() {
		done <- c.serveSessions(func() error { return errSessionEnded }, time.Hour)
	}()
	c.Close()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("serveSessions did not return after Close")
	}
}
