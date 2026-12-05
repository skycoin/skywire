//go:build !js

package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestAgentAppReplay runs the built in cx-agent as a launcher app on the
// replay tape of skycoin-cx-agents, which needs no model, and finds the
// expected output in the app log.
func TestAgentAppReplay(t *testing.T) {
	AppRegister()
	dir := t.TempDir()
	workDir := filepath.Join(dir, "local", "agent")
	require.NoError(t, os.MkdirAll(workDir, 0o750))
	tape, err := os.ReadFile("testdata/cx-agent-replay.tape.txt")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "tape.txt"), tape, 0o600)) //nolint:gosec // the test tape, into the test's temp dir
	expected, err := os.ReadFile("testdata/cx-agent-replay.expected-output.txt")
	require.NoError(t, err)

	procM, err := appserver.NewProcManager(nil, nil, nil, nil, ":0", "")
	require.NoError(t, err)
	defer procM.Close() //nolint:errcheck

	ac := appserver.AppConfig{Name: "agent", Binary: AgentAppName, Args: []string{"++host-calls=replay", "++recording-file=tape.txt"}, Port: 78}
	conf := launcher.AppLauncherConfig{
		Apps:       []appserver.AppConfig{ac},
		ServerAddr: ":0",
		BinPath:    filepath.Join(dir, "bin"),
		LocalPath:  filepath.Join(dir, "local"),
	}
	l, err := launcher.NewLauncher(logging.MustGetLogger("cx_agent_app_test"), conf, nil, nil, procM)
	require.NoError(t, err)

	start := time.Now()
	require.NoError(t, l.StartApp("agent", nil, nil))
	require.Eventually(t, func() bool {
		proc, ok := procM.ProcByName("agent")
		return ok && proc != nil
	}, 10*time.Second, 5*time.Millisecond, "cx-agent did not start")
	require.Eventually(t, func() bool {
		if proc, ok := procM.ProcByName("agent"); ok && proc != nil {
			return false
		}
		state, ok := l.AppState("agent")
		return ok && state.Status == appserver.AppStatusStopped
	}, 60*time.Second, 50*time.Millisecond, "cx-agent did not finish the replay")
	state, _ := l.AppState("agent")
	require.NotContains(t, state.DetailedStatus, "exited with code")

	logStore, err := appcommon.NewBBoltLogStore(filepath.Join(dir, "local", "agent_log.db"), "agent")
	require.NoError(t, err)
	lines, err := logStore.LogsSince(start)
	require.NoError(t, err)
	logged := strings.Join(lines, "\n")
	for _, want := range strings.Split(strings.TrimSpace(string(expected)), "\n") {
		if strings.TrimSpace(want) == "" {
			continue
		}
		require.Contains(t, logged, want)
	}
	left, err := filepath.Glob(filepath.Join(workDir, "cx-agent-*"))
	require.NoError(t, err)
	require.Empty(t, left, "the built in sources were left in the work dir")
}
