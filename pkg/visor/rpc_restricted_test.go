//go:build !js

// Package visor pkg/visor/rpc_restricted_test.go c3-vis-core
//
// The restricted registration served under
// hypervisor_rpc_restricted must refuse the methods the phone
// profile promises away, over the same gob wire an out-of-process
// hypervisor speaks, while the read calls remote management uses
// keep answering. Security review of mobile 0.0.16, finding 2.
package visor

import (
	"math/rand"
	"net"
	"net/rpc"
	"testing"

	gobrpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// callRPC registers registerFn on a server, serves it over a
// net.Pipe to a stdlib net/rpc client, and calls method.
func callRPC(t *testing.T, registerFn func(*gobrpc.Server, string, *RPC) error, method string, arg any, reply any) error {
	t.Helper()
	_, api, err := visorapi.NewMockRPCClient(rand.New(rand.NewSource(1)), 4, 4) //nolint:gosec // deterministic seed for the mock, not a secret
	require.NoError(t, err)

	gobSrv := gobrpc.NewServer()
	gateway := &RPC{visor: api, log: logging.MustGetLogger("visor.rpc-restricted-test")}
	require.NoError(t, registerFn(gobSrv, visorapi.RPCPrefix, gateway))

	clientConn, serverConn := net.Pipe()
	go func() {
		gobSrv.ServeConn(serverConn)
		_ = serverConn.Close() //nolint:errcheck // the pipe's cleanup; nothing to report to
	}()
	client := rpc.NewClient(clientConn)
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck

	return client.Call(visorapi.RPCPrefix+"."+method, arg, reply)
}

func TestRestrictedRPCRefusesDeniedMethods(t *testing.T) {
	err := callRPC(t, registerVisorRPCRestricted, "AddApp",
		&visorapi.SetAppAddIn{AppName: "rev-test", BinaryName: "../../system/bin/sh"}, new(struct{}))
	require.ErrorContains(t, err, "can't find", "a restricted server must not register AddApp")

	err = callRPC(t, registerVisorRPCRestricted, "SetConfigFields",
		new(map[string]any), new([]visorapi.ConfigFieldChange))
	require.ErrorContains(t, err, "can't find", "a restricted server must not register SetConfigFields")
}

func TestRestrictedRPCStillServesReads(t *testing.T) {
	require.NoError(t, callRPC(t, registerVisorRPCRestricted, "Summary", new(struct{}), new(visorapi.Summary)))
}

func TestFullRPCStillRegistersAddApp(t *testing.T) {
	// The full set keeps AddApp; the call reaches the method and the
	// mock answers, rather than failing dispatch.
	require.NoError(t, callRPC(t, registerVisorRPC, "AddApp",
		&visorapi.SetAppAddIn{AppName: "rev-test", BinaryName: "rev-test"}, new(struct{})))
}
