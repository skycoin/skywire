//go:build !no_ci

// End-to-end test of `skywire dmsg ip`. It points at the e2e dmsg-discovery so the
// reported IP is the visor's container IP, not the host's public IP.
package integration_test

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// firstIPLine returns the first non-empty, whitespace-trimmed line of s.
func firstIPLine(s string) string {
	for ln := range strings.SplitSeq(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t
		}
	}
	return ""
}

// TestEnv_DmsgIP runs `dmsg ip` from visor-b and checks that the reported IP is one of
// visor-b's own interface addresses.
func TestEnv_DmsgIP(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// dmsg ip stands up its own (one-shot) dmsg client and dials the e2e dmsg;
	// wait for discovery registration so the deployment dmsg is warm.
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

	// The test runs in the visor-b container, so these are visor-b's interface IPs. dmsgip
	// must report one of them.
	ipRes, err := env.execResult("ip -4 -o addr show")
	require.NoError(t, err, "failed to list container interface IPs")
	ifaceIPs := ipRes.Stdout()
	require.NotEmpty(t, ifaceIPs, "no interface IPs found")

	// `-z -c` reaches the e2e dmsg-discovery over plain HTTP and `-e 1` uses the single e2e
	// dmsg server.
	cmd := "/release/skywire dmsg ip -z -c " + dmsgDiscoveryURL + " -e 1"

	var reported string
	require.Eventually(t, func() bool {
		res, e := env.execResult(cmd)
		if e != nil || res.ExitCode != 0 {
			return false
		}
		reported = firstIPLine(res.Stdout())
		return net.ParseIP(reported) != nil
	}, 90*time.Second, 5*time.Second,
		"dmsg ip did not return a valid IP over the e2e dmsg (last: %q)", reported)

	// The reported IP must be one of visor-b's own interface addresses — proving
	// the dmsg server observed and echoed back THIS client's real source address.
	require.Contains(t, ifaceIPs, reported,
		"dmsg ip reported %q which is not one of visor-b's interface IPs (%s)", reported, strings.TrimSpace(ifaceIPs))
	t.Logf("dmsgip reported %s (a visor-b interface) over the e2e dmsg in %v", reported, time.Since(start).Round(time.Second))
}
