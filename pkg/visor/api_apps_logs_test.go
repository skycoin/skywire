//go:build !js

package visor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
)

// An app that ran and exited still has its logs read from the file it left.
// A name outside the config, or an app that never ran, has none.
func TestLogsSinceStoppedApp(t *testing.T) {
	conf, _ := newTestConfig(t)
	conf.LocalPath = t.TempDir()
	conf.Launcher.Apps = []appserver.AppConfig{{Name: "agent", Binary: "cx-agent"}, {Name: "never"}}
	procM, err := appserver.NewProcManager(nil, nil, nil, nil, ":0", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = procM.Close() }) //nolint:errcheck
	v := &Visor{conf: conf, procM: procM}

	start := time.Now().Add(-time.Second)
	store, err := appcommon.NewBBoltLogStore(filepath.Join(conf.LocalPath, "agent_log.db"), "agent")
	require.NoError(t, err)
	require.NoError(t, store.Store(time.Now(), "I am cx-agent"))

	lines, err := v.LogsSince(start, "agent")
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "I am cx-agent")

	_, err = v.LogsSince(start, "never")
	require.ErrorContains(t, err, "no saved logs")
	_, err = os.Stat(filepath.Join(conf.LocalPath, "never_log.db"))
	require.True(t, os.IsNotExist(err), "asking for logs created a log file")

	_, err = v.LogsSince(start, "../agent")
	require.ErrorContains(t, err, "is not found")
}
