//go:build !no_ci

// End-to-end test of the WebSocket (swsr) transport. WS shares the stcpr TCP port, so
// the peer's stcpr AR record is its ws:// endpoint.
package integration_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TestEnv_WSTransport creates swsr transports from visor-b to visor-a and visor-c,
// checks type, remote PK and listing, then removes them.
func TestEnv_WSTransport(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// Wait for DMSG discovery entries, because WS dial-by-PK resolves the peer's stcpr
	// record through the address resolver.
	for _, visor := range []string{visorA, visorB, visorC} {
		err := env.WaitForDmsgDiscoveryEntry(visor, 120*time.Second)
		if err != nil {
			t.Logf("Failed to find DMSG discovery entry for %s: %v", visor, err)
			if logs, logErr := env.ReadLog(visor); logErr == nil {
				t.Logf("Logs for %s:\n%s", visor, logs)
			}
		}
		require.NoError(t, err, "Visor %s not found in DMSG discovery", visor)
	}

	// The peer's stcpr AR record is registered asynchronously, so the retries absorb that
	// lag.
	const maxRetries = 5

	for _, remote := range []string{visorA, visorC} {
		pk := env.visorPKs[remote]

		addTpSum, err := env.VisorTpAddWithRetry(visorB, pk, types.WS, maxRetries)
		if err != nil {
			// WS should work on this network, so a failure is a real regression. Dump both ends'
			// logs.
			t.Logf("Failed to create WS transport from %s to %s: %v", visorB, remote, err)
			for _, v := range []string{visorB, remote} {
				if logs, logErr := env.ReadLog(v); logErr == nil {
					t.Logf("Logs for %s:\n%s", v, logs)
				}
			}
		}
		require.NoError(t, err, "WS transport %s->%s must be creatable", visorB, remote)
		require.Equal(t, types.WS, addTpSum.Type, "transport type must be WS (swsr)")
		require.Contains(t, addTpSum.Remote.Hex(), pk, "remote PK mismatch on WS transport")

		// The transport must be individually resolvable by its ID and report the
		// same remote — proves it was actually registered, not just returned by add.
		tpSum, err := env.VisorTpID(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, types.WS, tpSum.Type)
		require.Contains(t, tpSum.Remote.Hex(), pk)

		// And it must appear in the transport listing with the WS type.
		tps, err := env.VisorTpLs(visorB)
		require.NoError(t, err)
		found := false
		for _, tp := range tps {
			if tp.ID == addTpSum.ID {
				require.Equal(t, types.WS, tp.Type)
				found = true
				break
			}
		}
		require.True(t, found, "WS transport %s not found in visor-b transport list", addTpSum.ID)

		rmTpSum, err := env.VisorTpRm(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, "OK", rmTpSum)
		t.Logf("WS transport %s->%s created, verified, and removed", visorB, remote)
	}

	t.Logf("TestEnv_WSTransport completed in %v", time.Since(start).Round(time.Second))
}
