//go:build client_e2e

package nativee2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestVPNClient checks vpn-client reaches Running against vpn-server, and guards the
// skynet port 44 collision (#3544). It needs root or Windows admin.
func TestVPNClient(t *testing.T) {
	if !elevated() {
		t.Skip("vpn-client + vpn-server need root/admin (TUN devices + NAT); skipping")
	}
	pkB := visorPK(t, rpcB)

	stcpTransport(t, pkB)

	t.Cleanup(func() { _, _ = cli("vpn", "stop", "--rpc", rpcA) })

	// `vpn start` polls until Running, which needs the OS TUN device. One retry covers a
	// route that drops while first set up.
	const vpnAttempts = 2
	var out, lastErr string
	ok := false
	for attempt := 1; attempt <= vpnAttempts && !ok; attempt++ {
		var err error
		out, err = cliT(150*time.Second, "vpn", "start", "--rpc", rpcA, "--pk", pkB, "--timeout", "120")
		if err == nil && strings.Contains(strings.ToLower(out), "running") {
			ok = true
			break
		}
		lastErr = out
		t.Logf("vpn start (attempt %d/%d) not Running: %v %.120q", attempt, vpnAttempts, err, out)
		_, _ = cli("vpn", "stop", "--rpc", rpcA)
		if attempt < vpnAttempts {
			time.Sleep(10 * time.Second)
		}
	}
	if !ok {
		// `vpn start` only reports "Stopped!", so dump both visor logs, which hold the real
		// reason.
		dumpLog("visorA")
		dumpLog("visorB")
		dumpMatching("visorA", "vpn", 80)
		dumpMatching("visorB", "vpn", 80)
	}
	require.Truef(t, ok, "vpn-client never reached Running (TUN creation / route setup): %s", lastErr)
	// Running is reported before traffic flows. A client that dies on the first
	// packet back (the windows TUN short write) must fail here, not pass.
	time.Sleep(10 * time.Second)
	st, _ := cli("vpn", "status", "--rpc", rpcA)
	if !strings.Contains(strings.ToLower(st), "running") {
		dumpMatching("visorA", "vpn", 80)
		t.Fatalf("vpn-client stopped within 10s of reaching Running: %s", st)
	}
	t.Logf("vpn-client reached Running — TUN device created on %s", runtime.GOOS)
}

// elevated reports whether the process can create a TUN. On Windows os.Geteuid returns
// -1, so it tries and lets vpn start fail if not admin.
func elevated() bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return os.Geteuid() == 0
}
