// Package cliconfig cmd/skywire-cli/commands/config/gen_regen_old_pqseeds_test.go c4-vis-cli
package cliconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func configCmdRun(t *testing.T, args ...string) {
	t.Helper()
	RootCmd.SetArgs(args)
	require.NoError(t, RootCmd.Execute(), "skywire cli config %v", args)
}

// oldPQSeeds is the pq_seeds block develop builds of the removed PQ binding
// wrote into a config.
const oldPQSeeds = `{"mlkem768_seed":"aa11","mldsa65_seed":"bb22","recovery_digest":"cc33","recovery_algorithm":"slh-dsa-shake-128s","recovery_seed":"old-recovery-seed"}`

func oldPQSeedsAdd(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	m["pq_seeds"] = json.RawMessage(oldPQSeeds)
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
}

func oldPQSeedsRequire(t *testing.T, path, step string) {
	t.Helper()
	_, err := visorconfig.ReadFile(path)
	require.NoError(t, err, "%s leaves a config that loads", step)
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	require.JSONEq(t, oldPQSeeds, string(m["pq_seeds"]), "%s keeps the old pq_seeds block", step)
}

// A config from a develop build carries pq_seeds. This build has no field for
// it, so regeneration keeps it as an unknown key and never logs it.
func TestRegenKeepsOldPQSeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skywire-config.json")
	configCmdRun(t, "gen", "--nofetch", "-o", path)
	oldPQSeedsAdd(t, path)
	oldPQSeedsRequire(t, path, "the edited config")

	configCmdRun(t, "gen", "--nofetch", "-r", "-o", path)
	oldPQSeedsRequire(t, path, "config gen -r")

	var logged bytes.Buffer
	logging.SetOutputTo(&logged)
	t.Cleanup(func() { logging.SetOutputTo(os.Stderr) })
	configCmdRun(t, "update", "-i", path, "-o", path, "--log-level", "debug")
	oldPQSeedsRequire(t, path, "config update")
	require.Contains(t, logged.String(), "Updated file")
	require.NotContains(t, logged.String(), "old-recovery-seed")
	require.NotContains(t, logged.String(), "pq_seeds")
}
