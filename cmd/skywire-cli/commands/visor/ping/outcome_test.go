package ping

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

// Ctrl+C reaches Recv as a gRPC status, and the summary has to print after it.
func TestStreamClosed(t *testing.T) {
	for _, err := range []error{io.EOF, context.Canceled, status.Error(codes.Canceled, "context canceled")} {
		require.True(t, streamClosed(err), "%v", err)
	}
	for _, err := range []error{errors.New("x"), status.Error(codes.Unavailable, "visor went away")} {
		require.False(t, streamClosed(err), "%v", err)
	}
}

func TestMuxBwTrackerFailed(t *testing.T) {
	route := func(failed bool) *rpcgrpc.MuxRouteEstablished { return &rpcgrpc.MuxRouteEstablished{Failed: failed} }
	done := &rpcgrpc.MuxBandwidthDone{}
	good := []*rpcgrpc.MuxRouteEstablished{route(true), route(false)}
	require.False(t, (&muxBwTracker{routeSet: good, done: done}).failed())
	require.True(t, (&muxBwTracker{routeSet: good}).failed())
	require.True(t, (&muxBwTracker{routeSet: good, done: done, srvErr: "x"}).failed())
	require.True(t, (&muxBwTracker{routeSet: good[:1], done: done}).failed())
}

func TestMuxBwTUINeedsARoute(t *testing.T) {
	var out bytes.Buffer
	require.NotZero(t, cmdutil.Run(t.Context(), RootCmd, []string{"mux-bw-tui", "pk", "--routes", "-1"}, nil, &out, &out))
	require.Contains(t, out.String(), "--routes must be at least 1")
}
