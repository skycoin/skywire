//go:build !no_ci

// End-to-end test that data routes over STCP. STCP has no address resolver and the lowest
// preference, so all other transports are removed first.
package integration_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cliout/clitp"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// stcpTpView is the CLI's own transport type, so a renamed field fails to build. The RPC
// TransportSummary nests the byte counters under an omitted "log".
type stcpTpView = clitp.Transport

// VisorTpAddSTCP adds an STCP transport from visor to pk. STCP has no address resolver,
// so the peer's TCP address must be passed with --addr.
func (env *TestEnv) VisorTpAddSTCP(visor, pk, addr string) (*visorapi.TransportSummary, error) {
	cmd := fmt.Sprintf("/release/skywire cli --rpc %v:3435 tp add %s --type stcp --addr %s --json", visor, pk, addr)
	out, err := env.visorTpExec(cmd)
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// visorTpView reads the CLI transport view (with byte counters) for one transport
// id on visor.
func (env *TestEnv) visorTpView(visor, id string) (stcpTpView, error) {
	cmd := fmt.Sprintf("/release/skywire cli --rpc %v:3435 tp -i %s --json", visor, id)
	var out []stcpTpView
	if err := env.ExecJSON(cmd, &out); err != nil {
		return stcpTpView{}, err
	}
	if len(out) == 0 {
		return stcpTpView{}, fmt.Errorf("no transport %s on %s", id, visor)
	}
	return out[0], nil
}

// TestEnv_STCPDataRoute routes skychat data over STCP as the only path from visor-a to
// visor-b and checks the transport's byte counters.
func TestEnv_STCPDataRoute(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// Route setup and transport registration ride dmsg, so wait for the visors to
	// be registered before touching transports.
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

	// skychat is the data source/sink for the route; it must be running on both ends.
	env.VerifyAppRunning(t, visorA, "skychat")
	env.VerifyAppRunning(t, visorB, "skychat")

	// STCP must be the only path, or a lingering stcpr would win. Autoconnect does not
	// re-create stcpr between the test visors.
	require.NoError(t, env.RemoveAllTransports(visorA, visorB, visorC))
	time.Sleep(3 * time.Second)

	pkB := env.visorPKs[visorB]
	// STCP dials the peer's skywire-tcp listener (:7777), resolved from the
	// container hostname — no pk_table / address resolver involved.
	addr := fmt.Sprintf("%s:7777", visorB)

	var stcpTp *visorapi.TransportSummary
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		stcpTp, err = env.VisorTpAddSTCP(visorA, pkB, addr)
		if err == nil {
			break
		}
		t.Logf("STCP add attempt %d/3 failed: %v", attempt, err)
		time.Sleep(3 * time.Second)
	}
	require.NoError(t, err, "STCP transport visor-a->visor-b must be creatable")
	require.Equal(t, types.STCP, stcpTp.Type, "transport type must be STCP")
	require.Contains(t, stcpTp.Remote.Hex(), pkB, "remote PK mismatch on STCP transport")
	defer func() { _, _ = env.VisorTpRm(visorA, stcpTp.ID) }() //nolint // best-effort cleanup

	// Baseline: an idle transport moves a few bytes via keepalive/RTT ping-pong.
	before, err := env.visorTpView(visorA, stcpTp.ID.String())
	require.NoError(t, err)
	t.Logf("STCP transport baseline: sent=%d recv=%d", before.SentBytes, before.RecvBytes)

	// Route real application data A→B over the STCP transport.
	const msgs = 6
	payload := strings.Repeat("x", 256)
	for i := range msgs {
		resp, serr := env.SendSkyMessage(visorA, visorB, fmt.Sprintf("stcp-data-route-%d-%s", i, payload))
		require.NoError(t, serr, "skychat message %d over STCP failed", i)
		if resp != nil && resp.Body != nil {
			require.NoError(t, resp.Body.Close())
		}
	}

	// The sent-byte counter must grow well past the keepalive baseline, which proves the
	// data crossed STCP.
	var after stcpTpView
	require.Eventually(t, func() bool {
		after, err = env.visorTpView(visorA, stcpTp.ID.String())
		return err == nil && after.SentBytes > before.SentBytes+1000
	}, 20*time.Second, 1*time.Second,
		"STCP transport sent_bytes did not grow with app traffic (baseline sent=%d)", before.SentBytes)

	t.Logf("STCP data-route verified: sent %d→%d, recv %d→%d over %d skychat msgs in %v",
		before.SentBytes, after.SentBytes, before.RecvBytes, after.RecvBytes, msgs,
		time.Since(start).Round(time.Second))
}
