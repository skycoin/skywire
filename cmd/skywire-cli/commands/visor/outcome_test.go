package clivisor

import (
	"bytes"
	"errors"
	"net"
	"testing"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// visorStub answers only what the commands under test ask.
type visorStub struct {
	halt   func() error
	reload func() error
}

func (v visorStub) Shutdown(_ *struct{}, _ *struct{}) error { return v.halt() }

func (v visorStub) Reload(_ *struct{}, _ *struct{}) error { return v.reload() }

func (v visorStub) AlertsTest(_ *struct{}, out *[]alerts.Result) error {
	*out = []alerts.Result{{Channel: "email", Target: "a"}, {Channel: "webhook", Target: "b", Err: "refused"}}
	return nil
}

func runAgainst(t *testing.T, v func(net.Conn) visorStub, args ...string) (int, string) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer lis.Close() //nolint:errcheck
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			srv := rpc.NewServer()
			if err := srv.RegisterName(visorapi.RPCPrefix, v(conn)); err != nil {
				panic(err)
			}
			go srv.ServeConn(conn)
		}
	}()
	var out bytes.Buffer
	code := cmdutil.Run(t.Context(), RootCmd, append(args, "--rpc", lis.Addr().String()), nil, &out, &out)
	return code, out.String()
}

func TestHaltReportsARefusal(t *testing.T) {
	code, out := runAgainst(t, func(conn net.Conn) visorStub {
		return visorStub{halt: func() error { return conn.Close() }}
	}, "halt")
	require.Zero(t, code, out)
	require.Contains(t, out, "Visor was shut down")

	code, out = runAgainst(t, func(net.Conn) visorStub {
		return visorStub{halt: func() error { return rpc.ServerError("not allowed") }}
	}, "halt")
	require.NotZero(t, code)
	require.Contains(t, out, "not allowed")
}

func TestReloadReportsTheReason(t *testing.T) {
	code, out := runAgainst(t, func(net.Conn) visorStub {
		return visorStub{reload: func() error { return rpc.ServerError("a reload is already pending") }}
	}, "reload")
	require.NotZero(t, code)
	require.Contains(t, out, "a reload is already pending")
	require.NotContains(t, out, "Visor reloaded")
}

func TestAlertsTestFailsWithAChannel(t *testing.T) {
	code, out := runAgainst(t, func(net.Conn) visorStub { return visorStub{} }, "alerts", "test")
	require.Equal(t, 1, code, out)
	require.Contains(t, out, "webhook b: FAILED: refused")
}

func TestUserRefusesARemoteVisor(t *testing.T) {
	const pk = "027eac7508598d959e17d4d474d001f0e795e1758f68759eeb74fdb4131c9f9039"
	defer func(a string) { clirpc.Addr = a }(clirpc.Addr)
	var out bytes.Buffer
	require.NotZero(t, cmdutil.Run(t.Context(), RootCmd, []string{"user", "--rpc", "dmsg://" + pk}, nil, &out, &out))
	require.Contains(t, out.String(), "remote visor")
}

func TestHTTPNotFound(t *testing.T) {
	require.True(t, httpNotFound(errors.New("DMSG HTTP 404: no transports")))
	require.True(t, httpNotFound(errors.New("RPC DmsgHTTP: status 404")))
	require.True(t, httpNotFound(errors.New(`404 Not Found: {"error":"transport not found"}`)))
	require.False(t, httpNotFound(errors.New("dial 02404: timeout")))
}

func TestLogFollowNeedsAnInterval(t *testing.T) {
	var out bytes.Buffer
	require.NotZero(t, cmdutil.Run(t.Context(), RootCmd, []string{"log", "-f", "--interval", "0s"}, nil, &out, &out))
	require.Contains(t, out.String(), "--interval must be above 0")
}
