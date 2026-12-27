// Package appserver pkg/app/appserver/proclog_test.go c2-vis-appsvc
package appserver

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// TestAppLogHook_LevelsShareOneWriter checks that an Info line logged after a rotation is
// in the file on disk, so rotation loses no level's lines.
func TestAppLogHook_LevelsShareOneWriter(t *testing.T) {
	path := filepath.Join(logTestDir(t), "skywire.log")

	hook := newAppLogHook(path)

	log := logging.New()
	log.SetOutput(io.Discard) // the hook is what is under test
	log.SetLevel(logging.TraceLevel)
	log.AddHook(hook)

	log.Info("before rotation")

	// MaxSize is 1 MB; push well past it with DEBUG alone, which is what wins
	// the rotation race in a running app.
	filler := strings.Repeat("x", 1024)
	for range 1400 {
		log.Debug(filler)
	}

	log.Info("after rotation marker")
	log.Warn("warn marker")
	log.Error("error marker")

	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)

	entries, err := filepath.Glob(filepath.Join(filepath.Dir(path), "skywire-*.log"))
	require.NoError(t, err)
	require.NotEmpty(t, entries, "the log did not rotate; the test wrote too little to be meaningful")

	for _, want := range []string{"after rotation marker", "warn marker", "error marker"} {
		require.Contains(t, string(raw), want,
			"the current log file lost a line written after rotation")
	}
}

// logTestDir is a temp dir whose removal may fail, because the log writer has no Close
// and Windows keeps the file open.
func logTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "loghook")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) }) //nolint:errcheck
	return dir
}
