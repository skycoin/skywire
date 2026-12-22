// Package clirpc cmd/skywire-cli/commands/rpc/addr_test.go c4-vis-cli
package clirpc

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// A command in skywire sh uses its own SKYWIRE_RPC, and --rpc outranks it even
// when it names the default address.
func TestAddrOfRun(t *testing.T) {
	restore := Addr
	t.Cleanup(func() { Addr = restore })
	var got string
	root := &cobra.Command{Use: "t", SilenceUsage: true}
	c := &cobra.Command{Use: "c", Run: func(*cobra.Command, []string) { got = AddrOfRun() }}
	c.Flags().StringVar(&Addr, "rpc", DefaultRPCAddr, "")
	root.AddCommand(c)
	addr := func(env []string, args ...string) string {
		var out bytes.Buffer
		require.Equal(t, 0, cmdutil.RunEnv(context.Background(), env, root, append([]string{"c"}, args...), nil, &out, &out))
		return got
	}
	env := []string{RPCAddrEnvVar + "=shell:1"}
	require.Equal(t, "shell:1", addr(env))
	require.Equal(t, "flag:2", addr(env, "--rpc", "flag:2"))
	require.Equal(t, DefaultRPCAddr, addr(env, "--rpc", DefaultRPCAddr))
	require.Equal(t, DefaultRPCAddr, addr([]string{}), "the variable ends with its command")
}
