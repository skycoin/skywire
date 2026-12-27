//go:build !no_ci

package integration_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skyenv"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestMultiHopRoute forces skysocks traffic c, b, a over STCPR only and requires both
// legs to carry bytes. DMSG transports cannot be used in multi-hop routes.
func TestMultiHopRoute(t *testing.T) {
	tt := []IntegrationTestCase{
		{
			Name:                         "skysocks proxies HTTP over a 2-hop STCPR route via visor-b",
			ParticipatingVisorsHostNames: []string{visorC, visorB, visorA},
			AppsToRun: []AppToRun{
				{
					VisorHostName: visorA,
					AppName:       skyenv.SkysocksName,
					LauncherMode:  "internal",
				},
				// skysocks-client is started in the test body with `proxy start --pk`, because StartApp
				// does not set a server key for it.
			},
			AppArgsToSet: []AppArg{},
			TransportsToAdd: []Transport{
				// Two legs only — no direct c↔a — so the route must go via b.
				{FromVisorHostName: visorC, ToVisorHostName: visorB, Type: types.STCPR},
				{FromVisorHostName: visorB, ToVisorHostName: visorA, Type: types.STCPR},
			},
			Case: testMultiHopRouteViaB,
		},
	}

	RunIntegrationTestCase(t, tt)
}

// multiHopClientStartTimeoutSec bounds the `proxy start` wait. It is longer than
// single-hop because of the extra route-finder query and rule install.
const multiHopClientStartTimeoutSec = 90

func testMultiHopRouteViaB(t *testing.T, env *TestEnv) {
	serverPK := env.visorPKs[visorA]
	bridgePK := env.visorPKs[visorB]

	// min_hops=2 on visor-c rejects a direct c to a route, even if autoconnect recreates the
	// link. It is reset to 1 afterwards.
	require.NoError(t, env.SetVisorMinHops(visorC, 2), "failed to set min_hops=2 on visor-c")
	defer func() { _ = env.SetVisorMinHops(visorC, 1) }() //nolint:errcheck

	// Check the c-b leg and delete every direct c-a transport. min_hops=2 alone let a
	// leftover SUDPH transport form a 1-hop route, and SUDPH carries no traffic here.
	ctps, err := env.VisorTpLs(visorC)
	require.NoError(t, err, "Failed to list transports on visor-c")
	var cbTP string
	for _, tp := range ctps {
		if tp.Type == types.STCPR && tp.Remote.String() == bridgePK {
			cbTP = tp.ID.String()
			continue
		}
		// Any other c↔b transport goes too: route setup may pick it for the
		// first leg, and a SUDPH one carries nothing here.
		if tp.Remote.String() == serverPK || tp.Remote.String() == bridgePK {
			removeTransport(t, env, visorC, tp)
		}
	}
	require.NotEmpty(t, cbTP, "visor-c → visor-b STCPR transport not found")
	t.Logf("c↔b transport: %s", cbTP)

	// The same for the second leg: keep only b↔a STCPR.
	btps, err := env.VisorTpLs(visorB)
	require.NoError(t, err, "Failed to list transports on visor-b")
	for _, tp := range btps {
		if tp.Remote.String() == serverPK && tp.Type != types.STCPR {
			removeTransport(t, env, visorB, tp)
		}
	}

	// --existing-tp stops the client creating a direct shortcut, so the only route is
	// c, b, a.
	startCmd := fmt.Sprintf(
		"/release/skywire cli proxy start --rpc %s:3435 --pk %s --addr %s --internal --existing-tp --timeout %d",
		visorC, serverPK, proxyListenAddr, multiHopClientStartTimeoutSec,
	)
	startOut, startErr := env.Exec(startCmd)
	require.NoErrorf(t, startErr, "proxy start failed: %s", startOut)
	t.Logf("proxy start output: %s", startOut)

	// Best-effort cleanup so the manually-started client does not linger past
	// the test (the framework's reset only restarts visors listed in AppsToRun).
	defer env.StopAppBestEffort(AppToRun{VisorHostName: visorC, AppName: skyenv.SkysocksClientName})

	env.VerifyAppRunning(t, visorC, skyenv.SkysocksClientName)

	// Drive traffic immediately — the route is freshest right after start.
	proxyClient, err := env.NewProxyClient(visorC, "", "")
	require.NoError(t, err, "Failed to create SOCKS5 proxy client")

	const targetURL = "http://transport-discovery:9094/health"

	var status int
	var body []byte
	ok := false
	deadline := time.Now().Add(30 * time.Second)
	for attempt := 1; time.Now().Before(deadline); attempt++ {
		resp, reqErr := proxyClient.Get(targetURL)
		if reqErr != nil {
			t.Logf("attempt %d: proxied GET failed: %v", attempt, reqErr)
			time.Sleep(1 * time.Second)
			continue
		}
		status = resp.StatusCode
		body, _ = io.ReadAll(resp.Body) //nolint
		resp.Body.Close()               //nolint:errcheck,gosec
		if status == http.StatusOK {
			ok = true
			break
		}
		t.Logf("attempt %d: unexpected status %d", attempt, status)
		time.Sleep(1 * time.Second)
	}

	require.Truef(t, ok, "no successful proxied response to %s within timeout (last status %d)", targetURL, status)
	require.Truef(t, json.Valid(body), "proxied /health body is not valid JSON: %q", string(body))
	t.Logf("proxied /health response (%d bytes): %s", len(body), string(body))

	// Multi-hop proof: both legs must show non-zero bandwidth, which is only
	// possible if traffic flowed c → b → a (i.e. transited the intermediary).
	require.Truef(t,
		env.waitForNonZeroBandwidth(visorC, bridgePK, 10*time.Second),
		"c→b leg carried no bandwidth",
	)
	require.Truef(t,
		env.waitForNonZeroBandwidth(visorB, serverPK, 10*time.Second),
		"b→a leg carried no bandwidth (traffic did not transit visor-b)",
	)
}

// removeTransport deletes tp, best effort, because a transport already gone or re-added
// by autoconnect must not fail the test.
func removeTransport(t *testing.T, env *TestEnv, visor string, tp *visorapi.TransportSummary) {
	out, err := env.VisorTpRm(visor, tp.ID)
	if err != nil {
		t.Logf("could not remove %s %s transport %s to %s: %v (out: %s)", visor, tp.Type, tp.ID, tp.Remote, err, out)
		return
	}
	t.Logf("removed %s %s transport %s to %s", visor, tp.Type, tp.ID, tp.Remote)
}
