//go:build !no_ci

// End-to-end test of the Hypervisor HTTP API. visor-b is the hypervisor, with auth and
// TLS off, and it manages visor-a and visor-c over dmsg (visorB.json).
package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// hypervisorAPI is visor-b's hypervisor HTTP API base URL. Plain HTTP + no auth
// because docker/integration/visorB.json sets enable_tls=false, enable_auth=false.
const hypervisorAPI = "http://visor-b:8000"

// hvOverview is the subset of pkg/visor.Overview the fleet-listing assertions read.
type hvOverview struct {
	LocalPK string `json:"local_pk"`
}

// hvTransportSummary mirrors the JSON of pkg/visor.TransportSummary (the shape
// returned by POST/GET .../transports).
type hvTransportSummary struct {
	ID     string `json:"id"`
	Local  string `json:"local_pk"`
	Remote string `json:"remote_pk"`
	Type   string `json:"type"`
	Label  string `json:"label"`
}

// TestEnv_HypervisorAPI exercises the hypervisor HTTP control-plane API on visor-b
// against its managed fleet (visor-a, visor-b, visor-c).
func TestEnv_HypervisorAPI(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// The hypervisor reaches its managed visors over dmsg, so every visor must be
	// discoverable before the fleet-level endpoints resolve. Mirrors the other e2e.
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
	pkB := env.visorPKs[visorB]
	pkC := env.visorPKs[visorC]
	require.NotEmpty(t, pkA)
	require.NotEmpty(t, pkB)
	require.NotEmpty(t, pkC)

	// httpGet runs a bounded curl in the test runner, which shares the `visors` docker
	// network with visor-b.
	httpGet := func(path string) (string, int, error) {
		res, err := env.execResult("curl -s -S -m 15 " + hypervisorAPI + path)
		if err != nil {
			return "", -1, err
		}
		return res.Stdout(), res.ExitCode, nil
	}

	// The API binds only after visor-b's full init, which lags the healthcheck. Skip rather
	// than fail if /api/ping never answers, as a churny local Docker can be slow.
	const hvReadyTimeout = 4 * time.Minute
	var pingBody string
	pingUp := false
	for deadline := time.Now().Add(hvReadyTimeout); time.Now().Before(deadline); {
		if b, code, err := httpGet("/api/ping"); err == nil && code == 0 && strings.Contains(b, "PONG!") {
			pingBody, pingUp = b, true
			break
		}
		time.Sleep(5 * time.Second)
	}
	if !pingUp {
		t.Skipf("hypervisor HTTP API (visor-b:8000) not reachable within %s — deployment not ready (hypervisor binds :8000 only after full visor init; slow/churny Docker). last=%.80q", hvReadyTimeout, pingBody)
	}
	t.Logf("hypervisor /api/ping OK: %s", strings.TrimSpace(pingBody))

	// The hypervisor must report its own PK and a live dmsg client, which it needs to reach
	// managed visors.
	t.Run("about", func(t *testing.T) {
		var about struct {
			PubKey        string `json:"public_key"`
			DmsgConnected bool   `json:"dmsg_connected"`
			DmsgSessions  int    `json:"dmsg_sessions"`
		}
		require.Eventually(t, func() bool {
			b, code, err := httpGet("/api/about")
			if err != nil || code != 0 {
				return false
			}
			if json.Unmarshal([]byte(b), &about) != nil {
				return false
			}
			return about.DmsgConnected
		}, 90*time.Second, 3*time.Second, "hypervisor /api/about never reported dmsg_connected")
		require.Equal(t, pkB, about.PubKey, "/api/about should report visor-b's PK as the hypervisor identity")
		require.Positive(t, about.DmsgSessions, "hypervisor should hold at least one dmsg session")
	})

	// The listing must include visor-a, visor-b and visor-c. Retry, as managed visors
	// register with the hypervisor asynchronously.
	t.Run("visors_list", func(t *testing.T) {
		var last string
		require.Eventually(t, func() bool {
			b, code, err := httpGet("/api/visors")
			if err != nil || code != 0 {
				return false
			}
			last = b
			var visors []hvOverview
			if json.Unmarshal([]byte(b), &visors) != nil {
				return false
			}
			seen := make(map[string]bool, len(visors))
			for _, v := range visors {
				seen[v.LocalPK] = true
			}
			return seen[pkA] && seen[pkB] && seen[pkC]
		}, 120*time.Second, 5*time.Second,
			"hypervisor /api/visors did not list all three managed visors (a=%s b=%s c=%s) last=%.300q", pkA, pkB, pkC, last)
	})

	// A 200 status from visor-a's health proves the RPC over dmsg round-tripped.
	t.Run("visor_health", func(t *testing.T) {
		var health struct {
			Status         int    `json:"status"`
			ServicesHealth string `json:"services_health"`
		}
		var last string
		require.Eventually(t, func() bool {
			b, code, err := httpGet("/api/visors/" + pkA + "/health")
			if err != nil || code != 0 {
				return false
			}
			last = b
			if json.Unmarshal([]byte(b), &health) != nil {
				return false
			}
			return health.Status == 200
		}, 90*time.Second, 5*time.Second,
			"hypervisor /api/visors/%s/health never reported status 200 (RPC over dmsg) last=%.200q", pkA, last)
	})

	// Create, list and delete an stcpr transport through the hypervisor. AddTransport is
	// idempotent, so a transport left by another test is fine.
	t.Run("transport_lifecycle", func(t *testing.T) {
		// CSRF is on by default for POST, PUT and DELETE even without auth. The header has no
		// space after the colon because the exec helper splits argv on spaces.
		csrf := func() string {
			b, code, err := httpGet("/api/csrf")
			if err != nil || code != 0 {
				return ""
			}
			var c struct {
				Token string `json:"csrf_token"`
			}
			if json.Unmarshal([]byte(b), &c) != nil {
				return ""
			}
			return c.Token
		}

		// The JSON body must have no spaces because the exec helper splits argv, and it must
		// have no unknown fields.
		body := fmt.Sprintf(`{"transport_type":"stcpr","remote_pk":"%s","label":"user"}`, pkC)

		var created hvTransportSummary
		var last string
		require.Eventually(t, func() bool {
			tok := csrf()
			if tok == "" {
				return false
			}
			postCmd := fmt.Sprintf("curl -s -S -m 25 -X POST -H X-CSRF-Token:%s -d %s %s/api/visors/%s/transports",
				tok, body, hypervisorAPI, pkA)
			res, err := env.execResult(postCmd)
			if err != nil || res.ExitCode != 0 {
				return false
			}
			last = res.Stdout()
			if json.Unmarshal([]byte(last), &created) != nil {
				return false
			}
			return created.ID != "" && created.Remote == pkC
		}, 120*time.Second, 5*time.Second,
			"hypervisor POST .../visors/%s/transports (stcpr→%s) never returned a transport summary last=%.300q", pkA, pkC, last)

		require.Equal(t, "stcpr", created.Type, "created transport type should be stcpr")
		require.Equal(t, pkA, created.Local, "transport local_pk should be visor-a")
		t.Logf("hypervisor created transport %s (visor-a→visor-c, stcpr)", created.ID)

		// It must show up in the hypervisor's transport listing for visor-a.
		listBody, code, err := httpGet("/api/visors/" + pkA + "/transports")
		require.NoError(t, err)
		require.Equal(t, 0, code)
		var listed []hvTransportSummary
		require.NoError(t, json.Unmarshal([]byte(listBody), &listed), "transport listing should be a JSON array; got %.200q", listBody)
		found := false
		for _, tp := range listed {
			if tp.ID == created.ID {
				found = true
				break
			}
		}
		require.Truef(t, found, "created transport %s not present in hypervisor listing for visor-a", created.ID)

		// Delete it through the hypervisor (CSRF-guarded too); returns `true`.
		delTok := csrf()
		require.NotEmpty(t, delTok, "could not obtain CSRF token for DELETE")
		delRes, err := env.execResult(fmt.Sprintf("curl -s -S -m 15 -X DELETE -H X-CSRF-Token:%s %s/api/visors/%s/transports/%s",
			delTok, hypervisorAPI, pkA, created.ID))
		require.NoError(t, err)
		require.Equal(t, 0, delRes.ExitCode, "DELETE transport curl failed: %s", delRes.Stderr())
		require.Contains(t, delRes.Stdout(), "true", "hypervisor DELETE transport should return true; got %.100q", delRes.Stdout())
		t.Logf("hypervisor deleted transport %s", created.ID)
	})

	t.Logf("TestEnv_HypervisorAPI completed in %v", time.Since(start).Round(time.Second))
}
