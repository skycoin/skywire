package clirpc

import (
	"context"
	"errors"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type fakeVisor struct {
	visorapi.API
	name string
}

func (fakeVisor) Close() error { return nil }

func TestVisorSessionDialsAgainOnlyWhenConnectionIsLost(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, "old"},
		{rpc.ServerError("no such app"), "old"},
		{context.DeadlineExceeded, "old"},
		{rpc.ErrShutdown, "new"},
	} {
		s := &VisorSession{client: fakeVisor{name: "old"}, dial: func() (visorapi.API, error) {
			return fakeVisor{name: "new"}, nil
		}}
		require.Equal(t, c.err, s.Call(func(visorapi.API) error { return c.err }))
		var got string
		require.NoError(t, s.Call(func(a visorapi.API) error {
			got = a.(fakeVisor).name //nolint:errcheck
			return nil
		}))
		require.Equal(t, c.want, got, "after %v", c.err)
	}
}

// A visor that is still down leaves the old client, and the next call tries again.
func TestVisorSessionKeepsTryingToDial(t *testing.T) {
	dials := 0
	s := &VisorSession{client: fakeVisor{}, dial: func() (visorapi.API, error) {
		dials++
		return nil, errors.New("connection refused")
	}}
	for range 3 {
		require.ErrorIs(t, s.Call(func(visorapi.API) error { return rpc.ErrShutdown }), rpc.ErrShutdown)
	}
	require.Equal(t, 3, dials)
}

func TestFetchWithinGivesUp(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	_, err := fetchWithin(10*time.Millisecond, func() ([]byte, error) { <-block; return nil, nil })
	require.ErrorContains(t, err, "--timeout")

	body, err := fetchWithin(time.Minute, func() ([]byte, error) { return []byte("ok"), nil })
	require.NoError(t, err)
	require.Equal(t, "ok", string(body))
}

// An address that is dmsg:// already needs no entry in the deployment map.
func TestDmsgURLOf(t *testing.T) {
	require.Equal(t, "dmsg://abc:80/health", dmsgURLOf("dmsg://abc:80/health"))
	require.Empty(t, dmsgURLOf("http://example.com/health"))
}

func TestCallTimeoutTakesRequestTimeout(t *testing.T) {
	defer func(d time.Duration) { RequestTimeout = d }(RequestTimeout)
	RequestTimeout = 0
	require.Equal(t, time.Duration(Timeout)*time.Second, callTimeout())
	RequestTimeout = 2 * time.Minute
	require.Equal(t, 2*time.Minute, callTimeout())
}
