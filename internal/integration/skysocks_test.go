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
)

// TestSkysocks proxies HTTP from visor-c through visor-a over one direct STCPR hop with
// mux off, so the request is asserted strictly.
func TestSkysocks(t *testing.T) {
	tt := []IntegrationTestCase{
		{
			Name:                         "skysocks proxies HTTP over an STCPR route",
			ParticipatingVisorsHostNames: []string{visorC, visorA},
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
				{
					FromVisorHostName: visorC,
					ToVisorHostName:   visorA,
					Type:              types.STCPR,
				},
			},
			Case: testSkysocksOverStcpr,
		},
	}

	RunIntegrationTestCase(t, tt)
}

// skysocksClientStartTimeoutSec bounds the `proxy start` wait for Running, enough for
// route setup on a 2-core CI runner.
const skysocksClientStartTimeoutSec = 60

func testSkysocksOverStcpr(t *testing.T, env *TestEnv) {
	serverPK := env.visorPKs[visorA]

	// Sanity-check the c→a STCPR transport is in place before the client dials.
	tps, err := env.VisorTpLs(visorC)
	require.NoError(t, err, "Failed to list transports on visor-c")
	var stcprTP string
	for _, tp := range tps {
		if tp.Type == types.STCPR && tp.Remote.String() == serverPK {
			stcprTP = tp.ID.String()
			break
		}
	}
	require.NotEmpty(t, stcprTP, "visor-c → visor-a STCPR transport not found")
	t.Logf("c↔a STCPR transport: %s", stcprTP)

	// `proxy start` polls until Running, so success means the route group is up. mux
	// defaults to 1, which disables it.
	startCmd := fmt.Sprintf(
		"/release/skywire cli proxy start --rpc %s:3435 --pk %s --addr %s --internal --timeout %d",
		visorC, serverPK, proxyListenAddr, skysocksClientStartTimeoutSec,
	)
	startOut, startErr := env.Exec(startCmd)
	require.NoErrorf(t, startErr, "proxy start failed: %s", startOut)
	t.Logf("proxy start output: %s", startOut)

	// Drive traffic at once, because this route can collapse after about 80s through the
	// keepalive bug (see TestMux).
	env.VerifyAppRunning(t, visorC, skyenv.SkysocksClientName)

	// The first request can race route-group readiness, so retry briefly with tight pacing.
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

	// A JSON /health body proves we received a real service response through
	// the tunnel, not an empty body or a garbled proxy error.
	require.Truef(t, json.Valid(body), "proxied /health body is not valid JSON: %q", string(body))
	t.Logf("proxied /health response (%d bytes): %s", len(body), string(body))

	// The proxy must have moved real bytes on the transport to visor-a.
	require.Truef(t,
		env.waitForNonZeroBandwidth(visorC, serverPK, 10*time.Second),
		"skysocks proxy carried no bandwidth on the c→a transport",
	)
}
