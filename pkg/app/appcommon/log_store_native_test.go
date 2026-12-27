//go:build !js

// Package appcommon pkg/app/appcommon/log_store_native_test.go c2-vis-appsvc
package appcommon

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

func TestLogStoreKeepsLinesOfTheSameTime(t *testing.T) {
	store, err := NewBBoltLogStore(filepath.Join(t.TempDir(), "a_log.db"), "a")
	require.NoError(t, err)
	at := time.Now()
	for _, line := range []string{"one", "two", "three"} {
		require.NoError(t, store.Store(at, line))
	}
	lines, err := store.LogsSince(at.Add(-time.Second))
	require.NoError(t, err)
	require.Equal(t, []string{"one", "two", "three"}, lines)
	lines, err = store.LogsSince(at.Add(time.Second))
	require.NoError(t, err)
	require.Empty(t, lines)
}

// An app must start although its log file cannot be made.
func TestNewProcLoggerWithoutLogFile(t *testing.T) {
	appLog, store := NewProcLogger(ProcConfig{
		AppName: "a", LogDBLoc: filepath.Join(t.TempDir(), "missing", "a_log.db"),
	}, logging.NewMasterLogger())
	appLog.PackageLogger("x").Info("kept in memory")
	lines, err := store.LogsSince(time.Now().Add(-time.Minute))
	require.NoError(t, err)
	require.Contains(t, lines[len(lines)-1], "kept in memory")
}

func TestArgValWithEqualsSign(t *testing.T) {
	c := ProcConfig{ProcArgs: []string{"--srv=abc", "--netifc", "eth0", "--passcode="}}
	require.Equal(t, "abc", c.ArgVal("srv"))
	require.Equal(t, "eth0", c.ArgVal("netifc"))
	require.Empty(t, c.ArgVal("passcode"))
}
