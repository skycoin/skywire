// Package clirpc cmd/skywire-cli/commands/rpc/reconnect_test.go c4-vis-cli
package clirpc

import (
	"errors"
	"net/rpc"
	"testing"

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
	r := &Reconnector{client: old, dial: func() (visorapi.API, error) { dials++; return fresh, nil }}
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

	refused := errors.New("refused")
	require.ErrorIs(t, r.Call(func(visorapi.API) error { return refused }), refused)
	require.Equal(t, 1, dials, "an answer from the visor is no reason to reconnect")

	r.dial = func() (visorapi.API, error) { return nil, refused }
	err := r.Call(func(visorapi.API) error { return rpc.ErrShutdown })
	require.ErrorIs(t, err, refused)
	require.True(t, ConnectionLost(err), "a visor that is still down stays a lost connection")
	require.NoError(t, r.Close())
	require.Equal(t, 1, fresh.closed)
}
