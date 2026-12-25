package rpcutil

import (
	"encoding/gob"
	"errors"
	"net"
	"testing"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"
)

type methodMissingReceiver struct{}

func (methodMissingReceiver) Ping(_ *int, _ *int) error { return nil }

// Both ways to register a receiver must be recognized.
func TestMethodMissing(t *testing.T) {
	reflected := rpc.NewServer()
	require.NoError(t, reflected.RegisterName("app-visor", methodMissingReceiver{}))
	generated := rpc.NewServer()
	generated.HandleCall("app-visor.Ping", func(dec *gob.Decoder) (rpc.CallFunc, error) {
		return func() (any, error) { return new(int), nil }, dec.Decode(new(int))
	})
	for _, server := range []*rpc.Server{reflected, generated} {
		ours, theirs := net.Pipe()
		go server.ServeConn(theirs)
		client := rpc.NewClient(ours)
		require.NoError(t, client.Call("app-visor.Ping", new(int), new(int)))
		err := client.Call("app-visor.Newer", new(int), new(int))
		require.Error(t, err)
		require.True(t, MethodMissing(err), err)
		require.NoError(t, client.Close())
	}
	require.False(t, MethodMissing(nil))
	require.False(t, MethodMissing(errors.New("hypervisor not running")))
}
