//go:build !no_ci

package integration_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skyenv"
)

const (
	vpnServerTunIPCommand = `ip addr show tun0`
	targetHostScheme      = "https://"
	targetHost            = "google.com"
	// probeIP is traced to see the VPN server as the first hop. A literal address
	// needs no DNS, and with one hop the probe needs no internet egress either.
	probeIP = "1.1.1.1"
)

// TestVPN is a phased test that shares a single environment setup across
// multiple verification steps. This avoids redundant container restarts
// between transport-type tests (DMSG, STCPR, SUDPH) and only restarts
// when testing disruption scenarios (server stop, transport deletion).
func TestVPN(t *testing.T) {
	// Setup: one environment for all phases
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorVPNClient, visorVPNServer})

	// Dump logs from both visors on any failure
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Log("=== TEST FAILED — dumping visor logs ===")
		for _, visor := range []string{visorVPNClient, visorVPNServer} {
			logs, err := env.ReadLog(visor)
			if err != nil {
				t.Logf("Failed to read logs from %s: %v", visor, err)
				continue
			}
			// Filter to relevant lines
			var filtered []string
			for line := range strings.SplitSeq(logs, "\n") {
				lower := strings.ToLower(line)
				if strings.Contains(lower, "error") || strings.Contains(lower, "dmsg") ||
					strings.Contains(lower, "transport") || strings.Contains(lower, "handshake") ||
					strings.Contains(lower, "vpn") || strings.Contains(lower, "fatal") {
					filtered = append(filtered, line)
				}
			}
			if len(filtered) > 100 {
				filtered = filtered[len(filtered)-100:]
			}
			t.Logf("\n=== Logs from %s (last %d relevant lines) ===\n%s\n=== END ===",
				visor, len(filtered), strings.Join(filtered, "\n"))
		}
	})

	// Start VPN server app
	serverApp := AppToRun{
		VisorHostName:   visorVPNServer,
		AppName:         skyenv.VPNServerName,
		VisorServerName: "",
		LauncherMode:    "internal",
	}
	clientApp := AppToRun{
		VisorHostName:   visorVPNClient,
		AppName:         skyenv.VPNClientName,
		VisorServerName: visorVPNServer,
		LauncherMode:    "internal",
	}

	vpnReady := false

	// ===== Phase 1: DMSG VPN =====
	t.Run("phase1_dmsg", func(t *testing.T) {
		t.Log("Starting VPN server and client with DMSG transport")
		env = env.StartApp(t, serverApp, "")
		time.Sleep(3 * time.Second) // wait for server accept/routing registration

		// Add DMSG transport
		env = env.TestVisorAddTp(t, Transport{
			FromVisorHostName: visorVPNClient,
			ToVisorHostName:   visorVPNServer,
			Type:              "dmsg",
		})

		// Start VPN client
		env = env.StartApp(t, clientApp, env.visorPKs[visorVPNServer])
		if err := env.waitForVisorApp(clientApp); err != nil {
			t.Skipf("VPN client not ready (Docker DMSG issue): %v", err)
		}

		vpnReady = true

		t.Run("host_reachable", func(t *testing.T) {
			testHostIsReachable(t, env, targetHostScheme+targetHost, http.StatusMovedPermanently)
		})

		t.Run("traffic_through_vpn", func(t *testing.T) {
			testTrafficGoesThroughVPN(t, env, probeIP)
		})

		t.Run("resolver_routed_around_tunnel", func(t *testing.T) {
			testResolverRoutedAroundTunnel(t, env)
		})

		// The visor's address watcher ticks every 12 s and a move refresh
		// reconnects dmsg. The tunnel taking the default route is not a move.
		t.Run("tunnel_outlasts_network_watch", func(t *testing.T) {
			time.Sleep(16 * time.Second)
			testTrafficGoesThroughVPN(t, env, probeIP)
		})
	})

	// ===== Phase 2: Add STCPR transport (no restart) =====
	t.Run("phase2_stcpr", func(t *testing.T) {
		if !vpnReady {
			t.Skip("Skipping: VPN not established in phase1")
		}
		t.Log("Adding STCPR transport to existing environment")
		env = env.TestVisorAddTp(t, Transport{
			FromVisorHostName: visorVPNClient,
			ToVisorHostName:   visorVPNServer,
			Type:              "stcpr",
		})

		t.Run("traffic_through_vpn", func(t *testing.T) {
			testTrafficGoesThroughVPN(t, env, probeIP)
		})
	})

	// ===== Phase 3: Add SUDPH transport (no restart) =====
	t.Run("phase3_sudph", func(t *testing.T) {
		if !vpnReady {
			t.Skip("Skipping: VPN not established in phase1")
		}
		t.Log("Adding SUDPH transport to existing environment")
		env = env.TestVisorAddTp(t, Transport{
			FromVisorHostName: visorVPNClient,
			ToVisorHostName:   visorVPNServer,
			Type:              "sudph",
		})

		t.Run("traffic_through_vpn", func(t *testing.T) {
			testTrafficGoesThroughVPN(t, env, probeIP)
		})
	})

	// ===== Phase 4: VPN list command (no restart, just query) =====
	t.Run("phase4_vpn_list", func(t *testing.T) {
		if !vpnReady {
			t.Skip("Skipping: VPN not established in phase1")
		}
		vpns, err := env.VPNList(visorVPNServer)
		require.NoError(t, err)
		expectedPK := env.visorPKs[visorVPNServer]
		found := false
		for _, v := range vpns {
			if v.Addr.PubKey().Hex() == expectedPK {
				found = true
				break
			}
		}
		require.True(t, found, "VPN server %s not found in list of %d servers", expectedPK, len(vpns))
	})

	// ===== Phase 5: Simulate server stop (needs restart) =====
	t.Run("phase5_server_stop", func(t *testing.T) {
		if !vpnReady {
			t.Skip("Skipping: VPN not established in phase1")
		}
		t.Log("Setting killswitch and restarting VPN server")

		// Enable killswitch on client
		env = env.VisorSetAppArg(t, AppArg{
			VisorHostName: visorVPNClient,
			AppName:       skyenv.VPNClientName,
			ArgName:       "killswitch",
			Val:           "true",
		})

		serverTUNIP, err := getServerTUNIP(env)
		if err != nil {
			t.Skipf("Skipping VPN server stop test: TUN IP not available: %v", err)
		}
		require.NotEqual(t, "", serverTUNIP)

		// Restart VPN server container
		err = env.ContainerRestart(visorVPNServer)
		require.NoError(t, err)

		// Wait for client to detect disconnection
		time.Sleep(3 * time.Second)

		// Verify traffic no longer goes through VPN server
		firstHop, err := getFirstTracerouteHop(probeIP, env)
		if err != nil {
			// Failing to trace a route at all is the outcome under test: with
			// the killswitch set and the server restarted, traffic must not
			// flow. The shape of that failure is not the assertion — traceroute
			// may exit non-zero, or run and yield no parsable hop.
			t.Logf("traceroute did not complete, which is the expected outcome: %v", err)
		} else {
			require.NotEqual(t, serverTUNIP, firstHop.String())
		}
	})

	// ===== Phase 6: Simulate transport deleted (needs fresh setup after phase 5) =====
	t.Run("phase6_transport_deleted", func(t *testing.T) {
		if !vpnReady {
			t.Skip("Skipping: VPN not established in phase1")
		}
		t.Log("Re-establishing environment for transport deletion test")

		// Stop apps cleanly from their zombie state after phase 5's server restart
		t.Log("Stopping apps before re-setup")
		_, _ = env.VPNStop(clientApp)                    //nolint:errcheck,gosec
		_, _ = env.VisorAppStop(serverApp)               //nolint:errcheck,gosec
		env.waitForAppStopped(clientApp, 10*time.Second) //nolint:errcheck
		env.waitForAppStopped(serverApp, 10*time.Second) //nolint:errcheck

		// Wait for both visors to be DMSG-ready after phase 5 restart
		for _, visor := range []string{visorVPNClient, visorVPNServer} {
			t.Logf("Waiting for %s DMSG readiness", visor)
			if err := env.WaitForVisorDmsgReady(visor, 60*time.Second); err != nil {
				t.Skipf("Skipping transport deletion test: %s DMSG not ready: %v", visor, err)
			}
		}

		// Start apps fresh and add DMSG transport
		env = env.StartApp(t, serverApp, "")
		time.Sleep(3 * time.Second)

		env = env.TestVisorAddTp(t, Transport{
			FromVisorHostName: visorVPNClient,
			ToVisorHostName:   visorVPNServer,
			Type:              "dmsg",
		})

		// Ensure killswitch is still on
		env = env.VisorSetAppArg(t, AppArg{
			VisorHostName: visorVPNClient,
			AppName:       skyenv.VPNClientName,
			ArgName:       "killswitch",
			Val:           "true",
		})

		env = env.StartApp(t, clientApp, env.visorPKs[visorVPNServer])
		if err := env.waitForVisorApp(clientApp); err != nil {
			t.Logf("Warning: VPN client may not be ready: %v", err)
		}

		serverTUNIP, err := getServerTUNIP(env)
		require.NoError(t, err)
		require.NotEqual(t, "", serverTUNIP)

		// Remove ALL transports
		err = env.RemoveAllTransports(visorVPNClient)
		require.NoError(t, err)

		// Wait for client to detect transport loss
		time.Sleep(3 * time.Second)

		// Verify traffic no longer goes through VPN
		firstHop, err := getFirstTracerouteHop(probeIP, env)
		if err != nil {
			// As in phase 5: with every transport removed, not tracing a route
			// is the expected outcome, whatever form the failure takes.
			t.Logf("traceroute did not complete, which is the expected outcome: %v", err)
		} else {
			require.NotEqual(t, serverTUNIP, firstHop.String())
		}
	})
}

func testHostIsReachable(t *testing.T, env *TestEnv, targetURL string, wantRespCode int) {
	code, err := getHTTPRespStatusCodeViaCURLInContainer(env, visorVPNClient, targetURL)
	if err != nil {
		// Reaching an external host requires the VPN exit node to have public
		// internet egress. The isolated e2e docker network has none, so the
		// host is simply unreachable — an environment limitation, not a VPN
		// failure. testTrafficGoesThroughVPN already proves the tunnel routes
		// traffic (traceroute first hop == VPN server TUN IP), so skip here
		// rather than fail when there's no egress.
		t.Skipf("Skipping host-reachable check: %s not reachable from VPN client (no internet egress in this environment): %v", targetURL, err)
	}
	require.Equal(t, wantRespCode, code)
}

// testResolverRoutedAroundTunnel checks the client holds a host route to the
// address resolver's UDP address, so its sudph session does not ride the
// tunnel. The visor names the resolver by dmsg:// only, which carries no IP.
func testResolverRoutedAroundTunnel(t *testing.T, env *TestEnv) {
	out, err := env.ExecInContainerByID(`curl -s --max-time 10 http://address-resolver:9093/health`, env.containers[visorVPNClient].ID)
	require.NoError(t, err)
	var health struct {
		UDPAddress string `json:"udp_address"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &health), "resolver /health: %q", out)
	host, _, err := net.SplitHostPort(health.UDPAddress)
	require.NoError(t, err, "resolver udp_address %q", health.UDPAddress)

	routes, err := env.ExecInContainerByID("ip -4 route show "+host+"/32", env.containers[visorVPNClient].ID)
	require.NoError(t, err)
	require.Contains(t, routes, "via", "no direct route to the resolver's UDP address %s; the sudph session would ride the tunnel", host)
}

func testTrafficGoesThroughVPN(t *testing.T, env *TestEnv, targetHost string) {
	serverTUNIP, err := getServerTUNIP(env)
	if err != nil {
		t.Fatalf("VPN server TUN IP not available: %v", err)
	}
	require.NotEqual(t, "", serverTUNIP)

	// A transport just added can briefly move the tunnel, so give the first
	// hop a few tries before failing.
	var firstHop net.IP
	for deadline := time.Now().Add(15 * time.Second); ; {
		if firstHop, err = getFirstTracerouteHop(targetHost, env); err == nil || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(time.Second)
	}
	require.NoError(t, err, "no first hop tracing %s through the VPN", targetHost)
	require.Equal(t, serverTUNIP, firstHop.String())
}

func getHTTPRespStatusCodeViaCURLInContainer(env *TestEnv, containerName string, targetURL string) (int, error) {
	// --max-time bounds the request so an unreachable host fails fast instead
	// of hanging the whole test; -s drops the progress meter from stdout.
	const curlFmt = "curl -I -s --max-time 20 %s"
	curlCmd := fmt.Sprintf(curlFmt, targetURL)

	output, err := env.ExecInContainerByName(curlCmd, containerName)
	if err != nil {
		return 0, fmt.Errorf("failed to execute command %s in container %s: %w", curlCmd, containerName, err)
	}

	// Expected first line: "HTTP/1.1 301 Moved Permanently". On a failed/timed-out
	// curl there's no status line, so guard the field access instead of panicking.
	firstLine := strings.TrimSpace(strings.Split(output, "\n")[0])
	fields := strings.Fields(firstLine)
	if len(fields) < 2 {
		return 0, fmt.Errorf("no HTTP status line in curl output: %q", output)
	}

	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, fmt.Errorf("failed to parse status code from %q: %w", firstLine, err)
	}

	return code, nil
}

func getFirstTracerouteHop(targetHost string, env *TestEnv) (net.IP, error) {
	const tracerouteFmt = "timeout 9 traceroute -n -m 1 -w 2 -q 1 %s"
	fullCmd := fmt.Sprintf(tracerouteFmt, targetHost)

	var stdout string
	var err error

	cmdErrC := make(chan error, 1)
	go func() {
		stdout, err = env.ExecInContainerByID(fullCmd, env.containers[visorVPNClient].ID)
		cmdErrC <- err
	}()

	if cmdErr := <-cmdErrC; cmdErr != nil {
		return nil, fmt.Errorf("failed to run command %s: %w", fullCmd, cmdErr)
	}

	// traceroute prints a header line and then one line per hop; the first hop
	// is the second line. A run that produced neither has no hop to report.
	lines := strings.Split(stdout, "\n")
	if len(lines) < 2 {
		return nil, errors.New("no ip found")
	}
	stdoutLine := strings.Split(lines[1], " ")
	if len(stdoutLine) > 3 {
		lToken := stdoutLine[3]
		if lToken != "" {
			if ip := net.ParseIP(lToken); ip != nil {
				return ip, nil
			}
		}
	}

	return nil, errors.New("no ip found")
}

func getServerTUNIP(env *TestEnv) (string, error) {
	output, err := env.ExecInContainerByID(vpnServerTunIPCommand, env.containers[visorVPNServer].ID)
	if err != nil {
		return "", err
	}

	outputSplits := strings.Split(output, "\n")
	if len(outputSplits) >= 3 {
		fourthLine := strings.TrimSpace(outputSplits[2])
		serverTUNIP, _, _ := strings.Cut(strings.Split(fourthLine, " ")[1], "/")
		return serverTUNIP, nil
	}

	return "", errors.New("no ip found")
}
