//go:build !no_ci

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pqDiscoveryDmsg is the e2e dmsg discovery's dmsg address, from
// docker/integration/services-config.json. pq check fetches over dmsg.
const pqDiscoveryDmsg = "dmsg://02857a87410b3709eddb99bc00508cc7cfeb588d5ed87e3ef9d2aac838ad49470a:80"

// pqVisorConfig is where the e2e visors keep their config, and the visor
// keeps its PQ seeds in it.
const pqVisorConfig = "/opt/skywire/skywire-visor.json"

type pqBindingReport struct {
	ID      string             `json:"id"`
	Rebinds int                `json:"rebinds"`
	Binding *pqbinding.Binding `json:"binding"`
}

// pqDiscoveryBinding returns the binding the discovery holds for pk, or nil.
func pqDiscoveryBinding(t *testing.T, pk cipher.PubKey) *pqbinding.Binding {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s", dmsgDiscoveryURL, pk.Hex())) //nolint:noctx
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var b pqbinding.Binding
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&b))
	return &b
}

func pqDiscoveryHistory(t *testing.T, pk cipher.PubKey) []disc.PQRebindRecord {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s/history", dmsgDiscoveryURL, pk.Hex())) //nolint:noctx
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	var out []disc.PQRebindRecord
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// pqVisorBinding is the binding a visor publishes, from `visor pq binding`.
func (env *TestEnv) pqVisorBinding(visor string) (*pqbinding.Binding, error) {
	var r pqBindingReport
	if err := env.ExecJSON(fmt.Sprintf("/release/skywire cli visor --rpc %s:3435 pq binding --json", visor), &r); err != nil {
		return nil, err
	}
	if r.Binding == nil {
		return nil, fmt.Errorf("%s reported no binding", visor)
	}
	return r.Binding, nil
}

// pqWaitPublished waits until visor-a's binding is the one discovery holds
// and the visor's entry carries it.
func (env *TestEnv) pqWaitPublished(t *testing.T, pk cipher.PubKey, dc disc.APIClient) *pqbinding.Binding {
	t.Helper()
	var last string
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		own, err := env.pqVisorBinding(visorA)
		if err != nil {
			last = err.Error()
			time.Sleep(3 * time.Second)
			continue
		}
		stored := pqDiscoveryBinding(t, pk)
		entry, err := dc.Entry(context.Background(), pk)
		switch {
		case stored == nil:
			last = "discovery holds no binding yet"
		case err != nil:
			last = "entry: " + err.Error()
		case !own.SameContent(stored):
			last = "the visor's binding differs from the one discovery holds"
		case entry.PQBinding == nil || !entry.PQBinding.SameContent(stored):
			last = "the entry does not carry the binding yet"
		default:
			require.NoError(t, stored.Verify())
			return own
		}
		time.Sleep(3 * time.Second)
	}
	t.Fatalf("%s did not publish its pq binding: %s", visorA, last)
	return nil
}

// pqConfigSeeds reads the pq_seeds of a config file in a container.
func (env *TestEnv) pqConfigSeeds(t *testing.T, visor, path string) *pqidentity.Seeds {
	t.Helper()
	out, err := env.ExecInContainerByName("cat "+path, visor)
	require.NoError(t, err)
	var c struct {
		PQSeeds *pqidentity.Seeds `json:"pq_seeds"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &c), "%s is not JSON", path)
	return c.PQSeeds
}

// pqShell runs script with sh -c in a visor container. ExecInContainerByName
// splits its command on spaces, which breaks a quoted jq filter.
func (env *TestEnv) pqShell(t *testing.T, visor, script string) {
	t.Helper()
	c, ok := env.containers[visor]
	require.True(t, ok, "no container %s", visor)
	res, err := Exec(env.ctx, env.cli, c.ID, []string{"sh", "-c", script})
	require.NoError(t, err, script)
	require.Zero(t, res.ExitCode, "%s: %s %s", script, res.Stdout(), res.Stderr())
}

// pqConfigEdit applies a jq filter to the config of visor-a and restarts it.
func (env *TestEnv) pqConfigEdit(t *testing.T, filter string) {
	t.Helper()
	env.pqShell(t, visorA, fmt.Sprintf("/release/skywire cli util jq '%s' %s > /tmp/pq-edit.json && cat /tmp/pq-edit.json > %s",
		filter, pqVisorConfig, pqVisorConfig))
	restartedAt := time.Now()
	require.NoError(t, env.ContainerRestart(visorA))
	require.NoError(t, env.WaitForFreshDmsgDiscoveryEntry(visorA, 90*time.Second, restartedAt))
}

// pqWaitStatus waits until visor-a reports the PQ binding state want in its
// health, and returns that status.
func (env *TestEnv) pqWaitStatus(t *testing.T, want string) *visorapi.PQBindingStatus {
	t.Helper()
	var last string
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		var snap struct {
			Health *visorapi.HealthInfo `json:"health"`
		}
		err := env.ExecJSON(fmt.Sprintf("/release/skywire cli visor --rpc %s:3435 state --select health --json", visorA), &snap)
		switch {
		case err != nil:
			last = err.Error()
		case snap.Health == nil || snap.Health.PQBinding == nil:
			last = "visor state has no pq_binding status"
		case snap.Health.PQBinding.State == want:
			return snap.Health.PQBinding
		default:
			last = snap.Health.PQBinding.State + ": " + snap.Health.PQBinding.Reason
		}
		time.Sleep(3 * time.Second)
	}
	t.Fatalf("%s did not reach pq binding state %s: %s", visorA, want, last)
	return nil
}

// TestPQBinding runs the post-quantum binding life cycle on a real dmsg
// discovery with redis (docs/design/pq-identity.md §5): first bind, restart,
// config regeneration, an automatic rebind after the config lost its seeds,
// a refused replay, a refused binding fixed with a config backup, and a check
// of the chain from another visor over dmsg.
//
// nolint:funlen
func TestPQBinding(t *testing.T) {
	env := NewEnv().GatherContainersInfo().GatherVisorPKs([]string{visorA, visorB})
	var pk cipher.PubKey
	require.NoError(t, pk.Set(env.visorPKs[visorA]))
	dc := disc.NewHTTP(dmsgDiscoveryURL, http.DefaultClient, logging.MustGetLogger("pq_binding_e2e"))

	var first *pqbinding.Binding
	t.Run("first bind", func(t *testing.T) {
		first = env.pqWaitPublished(t, pk, dc)
		require.Equal(t, pqbinding.Label, first.Label)
		require.Equal(t, pqbinding.RecoveryAlgorithmSLHDSASHA2192s, first.RecoveryAlgorithm)
		require.Empty(t, pqDiscoveryHistory(t, pk))
		seeds := env.pqConfigSeeds(t, visorA, pqVisorConfig)
		require.NotNil(t, seeds, "the visor wrote its seeds into its config")
		require.NotEmpty(t, seeds.RecoverySeed, "the recovery seed is in the config")
		status := env.pqWaitStatus(t, visorapi.PQBindingStateBound)
		require.Equal(t, first.ID().Hex(), status.ID)
		require.Zero(t, status.Rebinds)
	})
	require.NotNil(t, first)
	id := first.ID()

	t.Run("restart publishes the identical binding", func(t *testing.T) {
		restartedAt := time.Now()
		require.NoError(t, env.ContainerRestart(visorA))
		require.NoError(t, env.WaitForFreshDmsgDiscoveryEntry(visorA, 90*time.Second, restartedAt))
		again := env.pqWaitPublished(t, pk, dc)
		require.Equal(t, first.ContentHash(), again.ContentHash())
		require.Empty(t, pqDiscoveryHistory(t, pk))
	})

	t.Run("config regeneration keeps the seeds and hides them", func(t *testing.T) {
		seeds := env.pqConfigSeeds(t, visorA, pqVisorConfig)
		require.NotNil(t, seeds)
		_, err := env.ExecInContainerByName("cp "+pqVisorConfig+" /tmp/pq-regen.json", visorA)
		require.NoError(t, err)
		out, err := env.ExecInContainerByName("/release/skywire cli config gen --nofetch -r -o /tmp/pq-regen.json", visorA)
		require.NoError(t, err, out)
		regen := env.pqConfigSeeds(t, visorA, "/tmp/pq-regen.json")
		require.NotNil(t, regen)
		require.Equal(t, *seeds, *regen)

		shown, err := env.ExecInContainerByName("/release/skywire cli config show --rpc localhost:3435", visorA)
		require.NoError(t, err)
		for _, secret := range []string{seeds.MLKEM, seeds.MLDSA, seeds.RecoverySeed, "pq_seeds"} {
			require.NotContains(t, shown, secret)
		}
	})

	var second *pqbinding.Binding
	t.Run("automatic rebind after the config lost its seeds", func(t *testing.T) {
		env.pqConfigEdit(t, "del(.pq_seeds.mlkem768_seed, .pq_seeds.mldsa65_seed)")
		status := env.pqWaitStatus(t, visorapi.PQBindingStateBound)
		require.Equal(t, id.Hex(), status.ID, "the ID survives the rebind")
		require.Equal(t, 1, status.Rebinds)

		second = env.pqWaitPublished(t, pk, dc)
		require.NotEqual(t, first.ContentHash(), second.ContentHash())
		require.NotEqual(t, first.RecoveryDigest, second.RecoveryDigest)
		history := pqDiscoveryHistory(t, pk)
		require.Len(t, history, 1)
		require.True(t, history[0].Replaced.SameContent(first))
		require.True(t, history[0].Rebind.Binding.SameContent(second))
		require.NoError(t, history[0].Rebind.Verify(history[0].Replaced))
	})
	require.NotNil(t, second)

	t.Run("replay refused", func(t *testing.T) {
		history := pqDiscoveryHistory(t, pk)
		require.NotEmpty(t, history)
		err := dc.(disc.PQRebinder).PQRebind(context.Background(), history[0].Rebind)
		require.ErrorIs(t, err, pqbinding.ErrRebindStale)
		stored := pqDiscoveryBinding(t, pk)
		require.True(t, stored.SameContent(second))
		require.Len(t, pqDiscoveryHistory(t, pk), 1)
	})

	var third *pqbinding.Binding
	t.Run("refused without the seed, rebound from a config backup", func(t *testing.T) {
		env.pqShell(t, visorA, "cp "+pqVisorConfig+" /tmp/pq-backup.json")
		env.pqConfigEdit(t, "del(.pq_seeds)")
		status := env.pqWaitStatus(t, visorapi.PQBindingStateRefused)
		require.Contains(t, status.Reason, "pq rebind --recovery")
		require.True(t, pqDiscoveryBinding(t, pk).SameContent(second), "discovery keeps its binding")

		out, err := env.ExecInContainerByName(fmt.Sprintf(
			"/release/skywire cli visor --rpc localhost:3435 pq rebind --recovery /tmp/pq-backup.json --url %s", pqDiscoveryDmsg), visorA)
		require.NoError(t, err, out)
		third = env.pqWaitPublished(t, pk, dc)
		require.False(t, third.SameContent(second))
		status = env.pqWaitStatus(t, visorapi.PQBindingStateBound)
		require.Equal(t, id.Hex(), status.ID)
		require.Len(t, pqDiscoveryHistory(t, pk), 2)
	})
	require.NotNil(t, third)

	t.Run("restart after the rebind keeps the new binding", func(t *testing.T) {
		restartedAt := time.Now()
		require.NoError(t, env.ContainerRestart(visorA))
		require.NoError(t, env.WaitForFreshDmsgDiscoveryEntry(visorA, 90*time.Second, restartedAt))
		again := env.pqWaitPublished(t, pk, dc)
		require.Equal(t, third.ContentHash(), again.ContentHash())
		env.pqWaitStatus(t, visorapi.PQBindingStateBound)
	})

	t.Run("pq check from another visor verifies the chain against the ID", func(t *testing.T) {
		var r pqBindingReport
		var err error
		for range 10 {
			err = env.ExecJSON(fmt.Sprintf("/release/skywire cli visor --rpc %s:3435 pq check %s --id %s --url %s --json",
				visorB, pk.Hex(), id.Hex(), pqDiscoveryDmsg), &r)
			if err == nil {
				break
			}
			time.Sleep(3 * time.Second)
		}
		require.NoError(t, err)
		require.NotNil(t, r.Binding)
		require.True(t, r.Binding.SameContent(third))
		require.Equal(t, id.Hex(), r.ID)
		require.Equal(t, 2, r.Rebinds)

		var wrong pqbinding.ID
		wrong[0] = 1
		err = env.ExecJSON(fmt.Sprintf("/release/skywire cli visor --rpc %s:3435 pq check %s --id %s --url %s --json",
			visorB, pk.Hex(), wrong.Hex(), pqDiscoveryDmsg), &r)
		require.Error(t, err, "a chain that does not start from the given ID is refused")
	})
}
