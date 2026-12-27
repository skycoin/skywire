//go:build !no_ci

// End-to-end test of the QUIC (squicr) transport. QUIC needs no STUN, so it is expected
// to succeed on the Docker network.
package integration_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TestEnv_QUICTransport creates squicr transports from visor-b to visor-a and visor-c,
// checks type, remote PK and listing, then removes them.
func TestEnv_QUICTransport(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// Wait for DMSG discovery entries, because QUIC dial-by-PK resolves the remote's UDP
	// endpoint through the address resolver.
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

	// QUIC registers its UDP port with the address resolver asynchronously, so the retries
	// below absorb that startup lag.
	const maxRetries = 5

	for _, remote := range []string{visorA, visorC} {
		pk := env.visorPKs[remote]

		addTpSum, err := env.VisorTpAddWithRetry(visorB, pk, types.QUIC, maxRetries)
		if err != nil {
			// QUIC should work on this network, so a failure is a real regression. Dump both ends'
			// logs.
			t.Logf("Failed to create QUIC transport from %s to %s: %v", visorB, remote, err)
			for _, v := range []string{visorB, remote} {
				if logs, logErr := env.ReadLog(v); logErr == nil {
					t.Logf("Logs for %s:\n%s", v, logs)
				}
			}
		}
		require.NoError(t, err, "QUIC transport %s->%s must be creatable", visorB, remote)
		require.Equal(t, types.QUIC, addTpSum.Type, "transport type must be QUIC (squicr)")
		require.Contains(t, addTpSum.Remote.Hex(), pk, "remote PK mismatch on QUIC transport")

		// The transport must be individually resolvable by its ID and report the
		// same remote — proves it was actually registered, not just returned by add.
		tpSum, err := env.VisorTpID(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, types.QUIC, tpSum.Type)
		require.Contains(t, tpSum.Remote.Hex(), pk)

		// And it must appear in the transport listing with the QUIC type.
		tps, err := env.VisorTpLs(visorB)
		require.NoError(t, err)
		found := false
		for _, tp := range tps {
			if tp.ID == addTpSum.ID {
				require.Equal(t, types.QUIC, tp.Type)
				found = true
				break
			}
		}
		require.True(t, found, "QUIC transport %s not found in visor-b transport list", addTpSum.ID)

		rmTpSum, err := env.VisorTpRm(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, "OK", rmTpSum)
		t.Logf("QUIC transport %s->%s created, verified, and removed", visorB, remote)
	}

	t.Logf("TestEnv_QUICTransport completed in %v", time.Since(start).Round(time.Second))
}
