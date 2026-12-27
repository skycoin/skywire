//go:build !no_ci

// End-to-end test of dmsghttp. `cli dmsg curl` uses the visor's dmsg client to fetch the
// address-resolver's /health, with no SOCKS5 proxy in between.
package integration_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestEnv_DmsgHTTP fetches the address-resolver's /health with `cli dmsg curl` and
// checks that the response is the AR's own health JSON.
func TestEnv_DmsgHTTP(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// The visor's dmsg client must have a live session before it can dial the
	// service over dmsg; wait for discovery registration first.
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

	// Without --sk, `cli dmsg curl` goes through the visor's DmsgHTTP RPC. Port 80 is the
	// services' dmsghttp port.
	url := fmt.Sprintf("dmsg://%s:80/health", arPK)
	cmd := fmt.Sprintf("/release/skywire cli --rpc %s:3435 dmsg curl %s", visorB, url)

	var body string
	require.Eventually(t, func() bool {
		res, err := env.execResult(cmd)
		if err != nil || res.ExitCode != 0 {
			return false
		}
		body = res.Stdout()
		return strings.Contains(body, `"service_name":"address-resolver"`)
	}, 90*time.Second, 5*time.Second,
		"dmsg curl did not fetch the address-resolver /health over dmsghttp (last body: %.200q)", body)

	// The health JSON must carry the AR's own dmsg address — confirms the dmsghttp
	// request reached THIS service over dmsg (not a local/HTTP fallback).
	require.Contains(t, body, arPK, "AR /health should advertise its own dmsg_address")
	t.Logf("dmsghttp fetched AR /health over dmsg (%d bytes) in %v", len(body), time.Since(start).Round(time.Second))
}
