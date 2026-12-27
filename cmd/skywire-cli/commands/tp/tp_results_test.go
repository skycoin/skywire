package clitp

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestVersionReportedParse(t *testing.T) {
	for reported, want := range map[string]string{
		"v1.3.34":       "1.3.34",
		"1.3.34 dirty":  "1.3.34",
		"1.3.34+dirty":  "1.3.34",
		"v1.3.34-dirty": "1.3.34-dirty",
		"1.3.34-0.20260207214945-9c1313404321 dirty": "1.3.34-0.20260207214945-9c1313404321",
	} {
		v, ok := versionReportedParse(reported)
		require.True(t, ok, reported)
		require.Equal(t, want, v.String())
	}
	for _, reported := range []string{"", "v", " ", "v ", "unknown"} {
		_, ok := versionReportedParse(reported)
		require.False(t, ok, "%q", reported)
	}
}

func TestTransportsOnlyInLogsListsEachOnce(t *testing.T) {
	active, gone := uuid.New(), uuid.New()
	logs := []visorapi.TransportLogEntry{{TpID: gone}, {TpID: active}, {TpID: gone}, {TpID: gone}}
	got := transportsOnlyInLogs(logs, map[string]bool{active.String(): true},
		map[string]struct{ recv, sent uint64 }{gone.String(): {recv: 6, sent: 9}})
	require.Equal(t, []inactiveTransport{{ID: gone, RecvBytes: 6, SentBytes: 9}}, got)
}

// tp add and tp tree register flags of the same names with other defaults.
func TestAddEdgeKeepsItsOwnDefaults(t *testing.T) {
	require.Equal(t, 30*time.Second, edgeTimeout)
	require.Empty(t, edgeTpdURL)
}

func TestAddRefusesCountsBelowOne(t *testing.T) {
	const pk = "027eac7508598d959e17d4d474d001f0e795e1758f68759eeb74fdb4131c9f9039"
	for flag, args := range map[string][]string{
		"--retries": {"add", pk, "--retries", "0"},
		"--batch":   {"add", "edge", pk, "--batch", "0"},
	} {
		var out bytes.Buffer
		require.NotZero(t, cmdutil.Run(context.Background(), RootCmd, args, nil, &out, &out))
		require.Contains(t, out.String(), flag+" must be at least 1")
	}
	var out bytes.Buffer
	require.NotZero(t, cmdutil.Run(context.Background(), RootCmd, []string{"add", "pv", "--retries", "0"}, nil, &out, &out))
	require.Contains(t, out.String(), "--retries must be at least 1")
}
