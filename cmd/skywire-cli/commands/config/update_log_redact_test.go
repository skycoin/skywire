// Package cliconfig cmd/skywire-cli/commands/config/update_log_redact_test.go c4-vis-cli
package cliconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// config update logs the config it wrote. The secret key and the PQ seeds
// stay out of that log, as they stay out of config show.
func TestUpdateLogRedactsSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skywire-config.json")
	configCmdRun(t, "gen", "--nofetch", "-o", path)
	seeds, err := pqidentity.SeedsGenerate()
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
	conf, err := visorconfig.ReadFile(path)
	require.NoError(t, err)

	var logged bytes.Buffer
	logging.SetOutputTo(&logged)
	t.Cleanup(func() { logging.SetOutputTo(os.Stderr) })
	configCmdRun(t, "update", "-i", path, "-o", path, "--log-level", "debug")

	out := logged.String()
	require.Contains(t, out, "Updated file")
	require.Contains(t, out, conf.PK.Hex(), "the public key is still shown")
	require.NotContains(t, out, conf.SK.Hex())
	require.NotContains(t, out, seeds.MLKEM)
	require.NotContains(t, out, seeds.MLDSA)
	require.NotContains(t, out, seeds.RecoverySeed)
	require.NotContains(t, out, "pq_seeds")

	after, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, conf.SK, after.SK, "the file itself keeps the key")
	require.Equal(t, *seeds, *after.PQSeeds, "and the seeds")
}
