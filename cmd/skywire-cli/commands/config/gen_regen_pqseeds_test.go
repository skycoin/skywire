// Package cliconfig cmd/skywire-cli/commands/config/gen_regen_pqseeds_test.go c4-vis-cli
package cliconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func configCmdRun(t *testing.T, args ...string) {
	t.Helper()
	RootCmd.SetArgs(args)
	require.NoError(t, RootCmd.Execute(), "skywire cli config %v", args)
}

func pqBindingOfConfig(t *testing.T, path string) (*visorconfig.V1, *pqbinding.Binding) {
	t.Helper()
	c, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	if c.PQSeeds == nil {
		return c, nil
	}
	id, err := c.PQSeeds.Identity(c.SK)
	require.NoError(t, err)
	return c, id.Binding
}

// The PQ seeds belong to sk, and every path that keeps sk on a regeneration
// keeps them too, so the binding rebuilt from the config is the same one.
func TestRegenKeepsPQSeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skywire-config.json")
	configCmdRun(t, "gen", "--nofetch", "-o", path)

	// The visor's first start writes fresh seeds into the config.
	c, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	require.Nil(t, c.PQSeeds, "config gen makes no seeds; the visor does")
	seeds, _, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	m["pq_seeds"], err = json.Marshal(seeds)
	require.NoError(t, err)
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	before, first := pqBindingOfConfig(t, path)
	require.NotNil(t, first)

	configCmdRun(t, "gen", "--nofetch", "-r", "-o", path)
	after, b := pqBindingOfConfig(t, path)
	require.Equal(t, before.SK, after.SK)
	require.Equal(t, *seeds, *after.PQSeeds, "config gen -r keeps the seeds")
	require.True(t, first.SameContent(b))
	require.Equal(t, first.ContentHash(), b.ContentHash())

	configCmdRun(t, "update", "-i", path, "-o", path, "--log-level", "debug")
	after, b = pqBindingOfConfig(t, path)
	require.Equal(t, "debug", after.LogLevel)
	require.Equal(t, *seeds, *after.PQSeeds, "config update keeps the seeds")
	require.Equal(t, first.ContentHash(), b.ContentHash())

	// A regen under another key drops them: they belong to the old key.
	_, otherSK := cipher.GenerateKeyPair()
	configCmdRun(t, "gen", "--nofetch", "-r", "-o", path, "--sk", otherSK.Hex())
	after, _ = pqBindingOfConfig(t, path)
	require.Equal(t, otherSK, after.SK)
	require.Nil(t, after.PQSeeds, "seeds never follow a different key")
}
