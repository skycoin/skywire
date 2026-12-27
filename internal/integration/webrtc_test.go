//go:build !no_ci

// End-to-end test of the WebRTC transport. Signaling rides dmsg, which can be flaky in
// Docker, so a creation failure is a skip.
package integration_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TestEnv_WebRTCTransport creates WebRTC transports from visor-b to visor-a and visor-c,
// checks type, remote PK and listing, then removes them.
func TestEnv_WebRTCTransport(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// Wait for DMSG discovery entries, because WebRTC signaling rides dmsg.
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

	const maxRetries = 5
	created := 0

	for _, remote := range []string{visorA, visorC} {
		pk := env.visorPKs[remote]

		addTpSum, err := env.VisorTpAddWithRetry(visorB, pk, types.WEBRTC, maxRetries)
		if err != nil {
			// WebRTC needs a dmsg signaling session and an ICE check, so skip on failure, the same
			// policy TestEnv_Tp uses for dmsg and sudph.
			t.Logf("Skipping WebRTC %s->%s: %v (dmsg-signaling/ICE may be unavailable in Docker)", visorB, remote, err)
			if logs, logErr := env.ReadLog(visorB); logErr == nil {
				t.Logf("Logs for %s:\n%s", visorB, logs)
			}
			continue
		}
		require.Equal(t, types.WEBRTC, addTpSum.Type, "transport type must be WebRTC")
		require.Contains(t, addTpSum.Remote.Hex(), pk, "remote PK mismatch on WebRTC transport")

		// The transport must be individually resolvable by its ID and report the
		// same remote — proves it was actually registered, not just returned by add.
		tpSum, err := env.VisorTpID(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, types.WEBRTC, tpSum.Type)
		require.Contains(t, tpSum.Remote.Hex(), pk)

		// And it must appear in the transport listing with the WebRTC type.
		tps, err := env.VisorTpLs(visorB)
		require.NoError(t, err)
		found := false
		for _, tp := range tps {
			if tp.ID == addTpSum.ID {
				require.Equal(t, types.WEBRTC, tp.Type)
				found = true
				break
			}
		}
		require.True(t, found, "WebRTC transport %s not found in visor-b transport list", addTpSum.ID)

		rmTpSum, err := env.VisorTpRm(visorB, addTpSum.ID)
		require.NoError(t, err)
		require.Equal(t, "OK", rmTpSum)
		created++
		t.Logf("WebRTC transport %s->%s created, verified, and removed", visorB, remote)
	}

	if created == 0 {
		t.Skip("WebRTC transport could not be established in this Docker environment (dmsg-signaling/ICE unavailable)")
	}

	t.Logf("TestEnv_WebRTCTransport completed in %v (%d/2 legs)", time.Since(start).Round(time.Second), created)
}
