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
)

// pqDiscoveryDmsg is the e2e dmsg discovery's dmsg address, from
// docker/integration/services-config.json. pq check fetches over dmsg.
const pqDiscoveryDmsg = "dmsg://02857a87410b3709eddb99bc00508cc7cfeb588d5ed87e3ef9d2aac838ad49470a:80"

// pqVisorConfig is where the e2e visors keep their config, and the visor
// writes its recovery file beside it.
const pqVisorConfig = "/opt/skywire/skywire-visor.json"

type pqBindingReport struct {
	ID      string             `json:"id"`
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

// TestPQBinding runs the post-quantum binding life cycle on a real dmsg
// discovery with redis (docs/design/pq-identity.md §5): first bind, restart,
// config regeneration, rebind through the recovery key, a refused replay and
// a check from another visor over dmsg.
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
		require.Empty(t, pqDiscoveryHistory(t, pk))
		seeds := env.pqConfigSeeds(t, visorA, pqVisorConfig)
		require.NotNil(t, seeds, "the visor wrote its seeds into its config")
	})
	require.NotNil(t, first)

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
		require.NotContains(t, shown, seeds.MLKEM)
		require.NotContains(t, shown, seeds.MLDSA)
		require.NotContains(t, shown, "pq_seeds")
	})

	var second *pqbinding.Binding
	t.Run("rebind through the recovery key", func(t *testing.T) {
		out, err := env.ExecInContainerByName(fmt.Sprintf(
			"/release/skywire cli visor --rpc localhost:3435 pq rebind --recovery /opt/skywire/%s --url %s",
			pqidentity.RecoveryFileName, pqDiscoveryDmsg), visorA)
		require.NoError(t, err, out)
		require.Contains(t, out, "Move it to offline storage")

		second = env.pqWaitPublished(t, pk, dc)
		require.NotEqual(t, first.ContentHash(), second.ContentHash())
		require.NotEqual(t, first.RecoveryDigest, second.RecoveryDigest)
		history := pqDiscoveryHistory(t, pk)
		require.Len(t, history, 1)
		require.True(t, history[0].Replaced.SameContent(first))
		require.True(t, history[0].Rebind.Binding.SameContent(second))
		require.NoError(t, history[0].Rebind.Verify(history[0].Replaced))

		rk, err := env.ExecInContainerByName("cat /opt/skywire/"+pqidentity.RecoveryFileName, visorA)
		require.NoError(t, err)
		require.Contains(t, rk, second.RecoveryDigest.Hex(), "the recovery file now holds the new key")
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

	t.Run("restart after the rebind keeps the new binding", func(t *testing.T) {
		restartedAt := time.Now()
		require.NoError(t, env.ContainerRestart(visorA))
		require.NoError(t, env.WaitForFreshDmsgDiscoveryEntry(visorA, 90*time.Second, restartedAt))
		again := env.pqWaitPublished(t, pk, dc)
		require.Equal(t, second.ContentHash(), again.ContentHash())
	})

	t.Run("pq check from another visor over dmsg", func(t *testing.T) {
		var r pqBindingReport
		var err error
		for range 10 {
			err = env.ExecJSON(fmt.Sprintf("/release/skywire cli visor --rpc %s:3435 pq check %s --url %s --json",
				visorB, pk.Hex(), pqDiscoveryDmsg), &r)
			if err == nil {
				break
			}
			time.Sleep(3 * time.Second)
		}
		require.NoError(t, err)
		require.NotNil(t, r.Binding)
		require.True(t, r.Binding.SameContent(second))
		require.Equal(t, second.ID().Hex(), r.ID)
	})
}
