// Package clirpc cmd/skywire-cli/commands/rpc/reconnect_test.go c4-vis-cli
package clirpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type closeCounter struct {
	visorapi.API
	closed int
}

func (c *closeCounter) Close() error { c.closed++; return nil }

func TestReconnector(t *testing.T) {
	old, fresh := &closeCounter{}, &closeCounter{}
	dials := 0
	r := NewReconnector(old, func() (visorapi.API, error) { dials++; return fresh, nil })
	ask := func(c visorapi.API) error {
		if c == visorapi.API(old) {
			return rpc.ErrShutdown
		}
		return nil
	}
	require.NoError(t, r.Call(ask))
	require.NoError(t, r.Call(ask))
	require.Equal(t, 1, dials)
	require.Equal(t, 1, old.closed)

	refused := rpc.ServerError("dial remote: EOF")
	require.ErrorIs(t, r.Call(func(visorapi.API) error { return refused }), refused)
	require.Equal(t, 1, dials, "an answer from the visor is no reason to reconnect")

	down := errors.New("connection refused")
	r.dial = func() (visorapi.API, error) { dials++; return nil, down }
	for range 3 {
		err := r.Call(func(visorapi.API) error { return rpc.ErrShutdown })
		require.ErrorIs(t, err, down)
		require.ErrorIs(t, err, ErrVisorGone)
	}
	require.Equal(t, 4, dials, "each call tries again")
	require.NoError(t, r.Close())
	require.Equal(t, 1, fresh.closed)
}

func TestConnectionLost(t *testing.T) {
	for _, err := range []error{
		rpc.ErrShutdown, io.EOF, io.ErrUnexpectedEOF, net.ErrClosed,
		&net.OpError{Op: "write", Err: errors.New("broken pipe")},
		fmt.Errorf("start failed: %w", rpc.ErrShutdown),
	} {
		require.True(t, ConnectionLost(err), "%v", err)
	}
	for _, err := range []error{
		nil, context.DeadlineExceeded, errors.New("no such app"),
		rpc.ServerError("read handshake: EOF"),
		fmt.Errorf("start failed: %w", rpc.ServerError("connection reset by peer")),
	} {
		require.False(t, ConnectionLost(err), "%v", err)
	}
}
