// Package visor pkg/visor/textlog_test.go c3-vis-core
package visor

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestTextLogHook_LevelsShareOneWriter checks that an Info line logged after a rotation is
// in the file on disk. With a writer per level, the others wrote to the renamed file.
func TestTextLogHook_LevelsShareOneWriter(t *testing.T) {
	path := filepath.Join(logTestDir(t), "skywire.log")

	hook := appserver.LogFileHook(path)

	log := logging.New()
	log.SetOutput(io.Discard) // the hook is what is under test
	log.SetLevel(logging.TraceLevel)
	log.AddHook(hook)

	log.Info("before rotation")

	// MaxSize is 1 MB; push well past it with DEBUG alone, which is what wins
	// the rotation race in a running visor.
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

// logTestDir is a temp dir whose removal may fail. The log writer has no Close, so on
// Windows the file is still open and t.TempDir's cleanup would fail the test.
func logTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "loghook")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) }) //nolint:errcheck
	return dir
}
