// Package cliconfig cmd/skywire-cli/commands/config/update_log_redact_test.go c4-vis-cli
package cliconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// config update logs the config it wrote. The secret key stays out of that
// log, as it stays out of config show.
func TestUpdateLogRedactsSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skywire-config.json")
	configCmdRun(t, "gen", "--nofetch", "-o", path)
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

	after, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, conf.SK, after.SK, "the file itself keeps the key")
}
