//go:build !no_ci

// End-to-end test of the dmsg client-server link over WebTransport (#3193), not the swtr
// skywire transport. The strict WT client cannot fall back to TCP or QUIC.
package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// dmsgServerPK is the deployment dmsg-server's public key
// (docker/integration/dmsg-server.json, run by visor-s).
const dmsgServerPK = "035915c609f71d0c7df27df85ec698ceca0cb262590a54f732e3bbd0cc68d89282"

// dmsgServerEntry is the subset of a dmsg-discovery server entry this test
// inspects: the WebTransport endpoint URL and its pinned cert hash.
type dmsgServerEntry struct {
	Static string `json:"static"`
	Server struct {
		Address    string `json:"address"`
		AddressWT  string `json:"address_wt"`
		CertHashWT string `json:"cert_hash_wt"`
	} `json:"server"`
}

// TestEnv_DmsgWebTransport checks that the dmsg-server advertises WebTransport in
// discovery and that a client fetches the AR /health over WebTransport only.
func TestEnv_DmsgWebTransport(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// The visors' dmsg clients must be registered before the dmsg-server's discovery entry
	// can be reliably queried.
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

	// Part 1. Poll the unfiltered /all_servers until the server entry has AddressWT and
	// CertHashWT, which ServeWebTransport registers asynchronously.
	allServersURL := fmt.Sprintf("%s/dmsg-discovery/all_servers", dmsgDiscoveryURL)
	var wtURL, certHash string
	require.Eventually(t, func() bool {
		res, err := env.execResult("curl -s -S -m 10 " + allServersURL)
		if err != nil || res.ExitCode != 0 {
			return false
		}
		var entries []dmsgServerEntry
		if json.Unmarshal([]byte(res.Stdout()), &entries) != nil {
			return false
		}
		for _, e := range entries {
			if strings.EqualFold(e.Static, dmsgServerPK) && e.Server.AddressWT != "" && e.Server.CertHashWT != "" {
				wtURL, certHash = e.Server.AddressWT, e.Server.CertHashWT
				return true
			}
		}
		return false
	}, 120*time.Second, 5*time.Second,
		"dmsg-server %s never advertised a WebTransport endpoint in discovery — is wt_address/public_address_wt set in docker/integration/dmsg-server.json?", dmsgServerPK)

	// The endpoint must be an https URL ending in the WT path, and the cert hash a 64 hex
	// char SHA-256, as pinned by serverCertificateHashes.
	require.Truef(t, strings.HasPrefix(wtURL, "https://"),
		"AddressWT should be an https:// URL, got %q", wtURL)
	require.Truef(t, strings.HasSuffix(wtURL, "/dmsg"),
		"AddressWT should end in the WebTransport /dmsg path, got %q", wtURL)
	require.Lenf(t, certHash, 64,
		"CertHashWT should be a 64-hex SHA-256, got %q", certHash)
	t.Logf("dmsg-server advertises dmsg-over-WebTransport at %s (cert %s…)", wtURL, certHash[:8])

	// Part 2. Use `cli dmsg curl`, as top-level `skywire dmsg curl` has no --wt or --disc.
	// --sk selects a standalone client and --wt with --disc forces strict WebTransport.
	url := fmt.Sprintf("dmsg://%s:%d/health", arPK, dmsgHTTPPort)
	cmd := fmt.Sprintf("/release/skywire cli dmsg curl --sk %s --wt --disc %s %s",
		testDmsgClientSK, dmsgDiscoveryURL, url)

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
	}, 120*time.Second, 5*time.Second,
		"dmsg curl --wt did not fetch the address-resolver /health over a WebTransport dmsg session (exit=%d stderr=%q body=%.150q)", lastExit, lastErr, body)

	// The health JSON must carry the AR's own dmsg address — confirms the request
	// reached THIS service over dmsg (not a local/HTTP fallback), over WT.
	require.Contains(t, body, arPK, "AR /health should advertise its own dmsg_address")
	t.Logf("dmsg-over-WebTransport fetched AR /health (%d bytes) in %v", len(body), time.Since(start).Round(time.Second))
}
