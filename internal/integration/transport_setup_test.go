//go:build !no_ci

// End-to-end test of the transport-setup HTTP API, which manages transports on remote
// visors over dmsg. It listens at http://transport-setup:80.
package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// transportSetupAPI is the HTTP API of the setup node, called inside visor-s because it
// listens on that host only. docker/integration/transport-setup.json sets the port.
const transportSetupAPI = "http://127.0.0.1:80"

// tpsTransport mirrors pkg/transport/setup.TransportResponse, which has no json tags, so
// the keys are the capitalized Go field names.
type tpsTransport struct {
	ID     string `json:"ID"`
	Local  string `json:"Local"`
	Remote string `json:"Remote"`
	Type   string `json:"Type"`
}

// TestEnv_TransportSetup exercises the transport-setup HTTP API end to end
// against the managed fleet (visor-a … visor-c).
func TestEnv_TransportSetup(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// The service reaches its target visors over dmsg, so every visor must be
	// discoverable before the API resolves. Mirrors the other dmsg e2e tests.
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

	pkA := env.visorPKs[visorA]
	pkC := env.visorPKs[visorC]
	require.NotEmpty(t, pkA)
	require.NotEmpty(t, pkC)

	// listTransports fetches visor pk's transports through the API. Returns the
	// parsed list and whether the call cleanly succeeded (exit 0 + valid JSON).
	listTransports := func(pk string) ([]tpsTransport, bool) {
		res, err := env.ExecInContainerByName(fmt.Sprintf("curl -s -S -m 20 %s/%s/transports", transportSetupAPI, pk), visorS)
		if err != nil {
			return nil, false
		}
		var tps []tpsTransport
		if json.Unmarshal([]byte(res), &tps) != nil {
			return nil, false
		}
		return tps, true
	}

	// Read path. Retry while the service's dmsg session and the visor RPC settle.
	t.Run("list", func(t *testing.T) {
		require.Eventually(t, func() bool {
			_, ok := listTransports(pkA)
			return ok
		}, 120*time.Second, 5*time.Second,
			"transport-setup GET /%s/transports never returned a valid transport list (is the service up on :80?)", pkA)
	})

	// Create path. SaveTransport is idempotent, so a transport that already exists is fine.
	body := fmt.Sprintf(`{"from":"%s","to":"%s","type":"stcpr"}`, pkA, pkC)
	addCmd := fmt.Sprintf("curl -s -S -m 25 -X POST -d %s %s/add", body, transportSetupAPI)

	var created tpsTransport
	var last string
	require.Eventually(t, func() bool {
		res, err := env.ExecInContainerByName(addCmd, visorS)
		if err != nil {
			return false
		}
		last = res
		if json.Unmarshal([]byte(last), &created) != nil {
			return false
		}
		return created.ID != "" && strings.EqualFold(created.Remote, pkC)
	}, 120*time.Second, 5*time.Second,
		"transport-setup POST /add (stcpr %s→%s) never returned a transport summary last=%.300q", pkA, pkC, last)

	require.Equal(t, "stcpr", created.Type, "created transport type should be stcpr")
	require.True(t, strings.EqualFold(created.Local, pkA), "transport Local should be visor-a")
	t.Logf("transport-setup created transport %s (visor-a→visor-c, stcpr)", created.ID)

	// --- 3. Verify it appears in the listing -----------------------------------
	tps, ok := listTransports(pkA)
	require.True(t, ok, "listing visor-a transports after add failed")
	found := false
	for _, tp := range tps {
		if strings.EqualFold(tp.ID, created.ID) {
			found = true
			break
		}
	}
	require.Truef(t, found, "created transport %s not present in transport-setup listing for visor-a", created.ID)

	// Remove over the local HTTP path, as the gateway blocks remote dmsg removal.
	rmBody := fmt.Sprintf(`{"from":"%s","id":"%s"}`, pkA, created.ID)
	rmRes, err := env.ExecInContainerByName(fmt.Sprintf("curl -s -S -m 20 -X POST -d %s %s/remove", rmBody, transportSetupAPI), visorS)
	require.NoError(t, err)
	require.Contains(t, rmRes, "true", "transport-setup /remove should report Result:true; got %.150q", rmRes)
	t.Logf("transport-setup removed transport %s", created.ID)

	t.Logf("TestEnv_TransportSetup completed in %v", time.Since(start).Round(time.Second))
}
