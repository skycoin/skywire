//go:build !no_ci

// End-to-end test of the visor's embedded dmsgweb SOCKS5 resolver against the AR over
// dmsg. It needs `dmsg_web: {enable: true}` in docker/integration/visorB.json.
package integration_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// dmsgWebProxy is the SOCKS5 address of the visor's embedded dmsgweb resolver
// (DmsgWebConfig default proxy_port 4445).
const dmsgWebProxy = "socks5h://127.0.0.1:4445"

// TestEnv_DmsgWeb fetches the AR's /health through visor-b's dmsgweb resolver and checks
// that it is the AR's own health JSON.
func TestEnv_DmsgWeb(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// The resolver dials the service over dmsg, so visor-b needs a live dmsg
	// session; wait for discovery registration first.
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

	// The resolver auto-starts from config, but start it too in case the launcher is late.
	// An "already running" error is harmless.
	if out, err := env.Exec("/release/skywire cli --rpc " + visorB + ":3435 visor app start dmsgweb"); err != nil {
		t.Logf("visor app start dmsgweb (non-fatal, may already be running): %v (%s)", err, strings.TrimSpace(out))
	}

	// Wait for the SOCKS5 listener on 4445. If it never binds, dmsg_web is most likely not
	// enabled in docker/integration/visorB.json.
	require.Eventually(t, func() bool {
		out, _ := env.Exec("ss -ltn") //nolint
		return strings.Contains(out, ":4445")
	}, 45*time.Second, 3*time.Second,
		"dmsgweb SOCKS5 proxy never bound on 127.0.0.1:4445 — is dmsg_web enabled in visor-b's config (docker/integration/visorB.json)?")

	// Retry to absorb the resolver's cold dmsg session to the AR, and capture diagnostics
	// so a failure can be debugged.
	url := fmt.Sprintf("http://%s.dmsg:80/health", arPK)
	cmd := fmt.Sprintf("curl -s -S -m 25 -x %s %s", dmsgWebProxy, url)

	var body, lastErr string
	var lastExit int
	require.Eventually(t, func() bool {
		res, err := env.execResult(cmd)
		if err != nil {
			lastErr = err.Error()
			return false
		}
		body, lastErr, lastExit = res.Stdout(), strings.TrimSpace(res.Stderr()), res.ExitCode
		return res.ExitCode == 0 && strings.Contains(body, `"service_name":"address-resolver"`)
	}, 90*time.Second, 5*time.Second,
		"dmsgweb did not return the address-resolver /health over dmsg (curl exit=%d stderr=%q body=%.150q)", lastExit, lastErr, body)

	// The health JSON must carry the AR's own dmsg address — confirms the request
	// reached THIS service over dmsg (not some local/upstream fallback).
	require.Contains(t, body, arPK, "AR /health should advertise its own dmsg_address")
	t.Logf("dmsgweb fetched AR /health over dmsg (%d bytes) in %v", len(body), time.Since(start).Round(time.Second))
}
