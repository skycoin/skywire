// Package cliconfig cmd/skywire-cli/commands/config/gen_regen_unknown_test.go c4-vis-cli
package cliconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// configKeyAdd writes a top-level key and a key inside the launcher block that no
// field of this build models, as a newer build would.
func configKeyAdd(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	m["future_setting"] = json.RawMessage(`{"enabled":true}`)
	var launcherConf map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(m["launcher"], &launcherConf))
	launcherConf["future_launcher_knob"] = json.RawMessage(`7`)
	m["launcher"], err = json.Marshal(launcherConf)
	require.NoError(t, err)
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
}

func configKeysRequire(t *testing.T, path, step string) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m), "%s wrote valid JSON", step)
	require.JSONEq(t, `{"enabled":true}`, string(m["future_setting"]), "%s keeps an unknown top-level key", step)
	var launcherConf map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(m["launcher"], &launcherConf))
	require.Equal(t, "7", string(launcherConf["future_launcher_knob"]), "%s keeps an unknown nested key", step)
}

// A key a newer build added survives config gen -r and config update, so a
// regeneration by this build does not erase a setting it does not know.
func TestRegenKeepsUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skywire-config.json")
	configCmdRun(t, "gen", "--nofetch", "-o", path)
	configKeyAdd(t, path)

	configCmdRun(t, "gen", "--nofetch", "-r", "-o", path)
	configKeysRequire(t, path, "config gen -r")

	configCmdRun(t, "update", "-i", path, "-o", path, "--log-level", "debug")
	configKeysRequire(t, path, "config update")

	other := filepath.Join(dir, "other.json")
	configCmdRun(t, "gen", "--nofetch", "-o", other)
	configCmdRun(t, "update", "-i", path, "-o", other, "--log-level", "info")
	configKeysRequire(t, other, "config update with a separate input")
}
