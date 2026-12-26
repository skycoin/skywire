package dmsg

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLostSessionBudget covers re-dialing a lost server, which avoids an entry update
// (#4086), with a budget so a dead server is dropped.
func TestLostSessionBudget(t *testing.T) {
	ce := &Client{}
	srv := mkPK(t)

	// Nothing dropped yet.
	_, ok := ce.takeLostSession()
	require.False(t, ok)

	// A drop is retried up to lostSessionMaxRetries times.
	ce.noteLostSession(srv)
	for i := range lostSessionMaxRetries {
		pk, ok := ce.takeLostSession()
		require.True(t, ok, "attempt %d should still have budget", i)
		require.Equal(t, srv, pk)
	}

	// Budget spent: the entry is dropped rather than retried forever, so the
	// Serve loop falls through to the next candidate.
	_, ok = ce.takeLostSession()
	require.False(t, ok)
	require.Empty(t, ce.lostSession)
}

// TestLostSessionRenoteKeepsBudget checks that a flapping server cannot reset its retry
// budget on each drop.
func TestLostSessionRenoteKeepsBudget(t *testing.T) {
	ce := &Client{}
	srv := mkPK(t)

	ce.noteLostSession(srv)
	_, ok := ce.takeLostSession()
	require.True(t, ok)

	// Re-noting the same server must not clear the attempt already charged.
	ce.noteLostSession(srv)
	require.Equal(t, 1, ce.lostSession[srv])
}

// TestClearLostSession covers the success path: once a session is restored the
// server is no longer a re-dial candidate.
func TestClearLostSession(t *testing.T) {
	ce := &Client{}
	srv := mkPK(t)

	ce.noteLostSession(srv)
	ce.clearLostSession(srv)

	_, ok := ce.takeLostSession()
	require.False(t, ok)
}
