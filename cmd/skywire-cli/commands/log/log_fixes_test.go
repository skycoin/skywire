package clilog

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestDownloadSizeLimitWithoutLength(t *testing.T) {
	size := 1024
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()           // no Content-Length
		_, _ = w.Write(make([]byte, size)) //nolint:errcheck
	}))
	defer srv.Close()
	log := logging.MustGetLogger("test")
	require.NoError(t, downloadDmsg(context.Background(), log, srv.Client(), io.Discard, srv.URL, 1))
	size = 100 * 1024
	var got bytes.Buffer
	require.Error(t, downloadDmsg(context.Background(), log, srv.Client(), &got, srv.URL, 1))
	require.LessOrEqual(t, got.Len(), 1025)
}

func TestFailedWriteKeepsOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.json")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	require.Error(t, fileStagedWrite(path, func(w io.Writer) error {
		_, _ = w.Write([]byte("ne")) //nolint:errcheck
		return io.ErrUnexpectedEOF
	}))
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "old", string(got))
	left, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, left, 1)
}

func TestSyncToBackupKeepsHealthTime(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	require.NoError(t, os.WriteFile(filepath.Join(src, "health.json"), []byte("{}"), 0o600))
	require.NoError(t, os.Chtimes(filepath.Join(src, "health.json"), old, old))
	syncToBackup(logging.MustGetLogger("test"), src, dst)
	fi, err := os.Stat(filepath.Join(dst, "health.json"))
	require.NoError(t, err)
	require.True(t, fi.ModTime().Equal(old))
}

// TestLogBadMinVersionExits also shows that the exit belongs to the command line
// and not to Run, which the rewards cycle calls.
func TestLogBadMinVersionExits(t *testing.T) {
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	args := []string{"--minv", "bogus"}
	require.Equal(t, 1, cmdutil.Run(context.Background(), RootCmd, args, strings.NewReader(""), &out, &out))

	old := minv
	defer func() { minv, collectFailed = old, false }()
	minv = "bogus"
	RootCmd.Run(RootCmd, nil)
	require.True(t, collectFailed)
}

func TestTplogsMarksUnchanged(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	dir := filepath.Join(t.TempDir(), "a b's")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pk"), 0o750))
	for day, row := range map[string]string{"2026-01-01": "tp1,5,7,1\ntp2,5,7,1\n", "2026-01-02": "tp1,5,7,2\ntp2,7,5,2\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pk", day+".csv"), []byte(row), 0o600))
	}
	for tp, color := range map[string]string{"tp1": "\x1b[34m", "tp2": "\x1b[33m"} {
		for _, other := range []string{"2026-01-01", "2026-01-02"} {
			rows := map[string]string{"tp12026-01-01": "tp1,5,7,1\n", "tp12026-01-02": "tp1,5,7,2\n",
				"tp22026-01-01": "tp2,5,7,1\n", "tp22026-01-02": "tp2,7,5,2\n"}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "pk", other+".csv"), []byte(rows[tp+other]), 0o600))
		}
		out, err := exec.Command(bash, "-c", tplogscript+"\n_tplogs \"$1\"", "bash", dir).Output() //nolint:gosec
		require.NoError(t, err)
		require.Contains(t, string(out), color+"2026-01-02 "+tp, tp)
	}
}
