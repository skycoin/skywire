package clisvc

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestServiceByPK(t *testing.T) {
	const known = "027eac7508598d959e17d4d474d001f0e795e1758f68759eeb74fdb4131c9f9039"
	const other = "03160010f0b606918129708b9727a11b10282d99b5475f41c0568b49ade3feda9e"
	services := map[string]string{"Route Finder": "dmsg://" + known + ":80", "Address Resolver": "http://ar.example"}

	got, err := serviceByPK(services, known)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"Route Finder": "dmsg://" + known + ":80"}, got)

	got, err = serviceByPK(services, other)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"service": "dmsg://" + other + ":80"}, got)

	_, err = serviceByPK(services, "nope")
	require.Error(t, err)
}

func TestHealthExitStatus(t *testing.T) {
	for status, want := range map[string]int{"OK": 0, "N/A": 0, "DOWN": 1, "ERROR(503)": 1} {
		run := healthCmd.Run
		healthCmd.Run = func(cmd *cobra.Command, _ []string) {
			printHealthResults(cmd, []visorapi.ServiceHealthEntry{{Name: "a", Status: "OK"}, {Name: "b", Status: status}})
		}
		var out bytes.Buffer
		got := cmdutil.Run(t.Context(), RootCmd, []string{"health"}, nil, &out, &out)
		healthCmd.Run = run
		require.Equal(t, want, got, status)
		require.Contains(t, out.String(), status)
	}
}

func TestFetchDirectlyIsUndone(t *testing.T) {
	undo := fetchDirectly()
	require.True(t, clirpc.NoRPC && clirpc.NoCXO)
	undo()
	require.False(t, clirpc.NoRPC || clirpc.NoCXO)
}
