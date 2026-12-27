//go:build !js

// Package appcommon pkg/app/appcommon/log_store_native_test.go c2-vis-appsvc
package appcommon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0magnet/bbolt"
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

func logStoreLines(t *testing.T, store LogStore) []string {
	t.Helper()
	lines, err := store.LogsSince(time.Unix(0, 0))
	require.NoError(t, err)
	return lines
}

func TestLogStoreDropsTheOldestLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a_log.db")
	opened, err := NewBBoltLogStore(path, "a")
	require.NoError(t, err)
	store := opened.(*bBoltLogStore)
	store.linesMax = 20
	at := time.Now().Add(-time.Hour)
	for i := range 60 {
		require.NoError(t, store.Store(at.Add(time.Duration(i)*time.Second), strconv.Itoa(i)))
	}
	lines := logStoreLines(t, store)
	require.LessOrEqual(t, len(lines), 22)
	require.Equal(t, "59", lines[len(lines)-1])
}

// A file that grew without a limit loses its old lines and its size at the next start.
func TestLogStoreShrinksALongFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a_log.db")
	store := &bBoltLogStore{dbpath: path, bucket: []byte("a"), mx: logFileLock(path)}
	at := time.Now().Add(-10 * time.Hour)
	line := strings.Repeat("x", 200)
	require.NoError(t, store.bucketUpdate(func(b *bbolt.Bucket) error {
		for i := range logLinesMax * 2 {
			if err := linePut(b, at.Add(time.Duration(i)*time.Second/2).Format(timeLayout), []byte(strconv.Itoa(i)+line)); err != nil {
				return err
			}
		}
		return nil
	}))
	before, err := os.Stat(path)
	require.NoError(t, err)

	opened, err := NewBBoltLogStore(path, "a")
	require.NoError(t, err)
	lines := logStoreLines(t, opened)
	require.Len(t, lines, logLinesMax)
	require.Equal(t, strconv.Itoa(logLinesMax*2-1)+line, lines[len(lines)-1])
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.Less(t, after.Size(), before.Size()*2/3)
	require.NoFileExists(t, path+shrunkSuffix)
}
