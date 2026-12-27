//go:build unix

package cliutil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func foreachTestSet(t *testing.T, parallel int, stopOn string, timeout time.Duration) {
	p, s, d, q, sh := foreachParallel, foreachStopOn, foreachTimeout, foreachQuiet, foreachShell
	t.Cleanup(func() { foreachParallel, foreachStopOn, foreachTimeout, foreachQuiet, foreachShell = p, s, d, q, sh })
	foreachParallel, foreachStopOn, foreachTimeout, foreachQuiet, foreachShell = parallel, stopOn, timeout, true, "/bin/sh"
}

func TestForeachTimeoutStopsChildren(t *testing.T) {
	foreachTestSet(t, 1, "", 200*time.Millisecond)
	mark := filepath.Join(t.TempDir(), "mark")
	start := time.Now()
	r := runForeach(context.Background(), []string{mark}, "(sleep 1; touch {pk}) | cat")
	require.True(t, r[0].TimedOut)
	require.Less(t, time.Since(start), time.Second)
	time.Sleep(time.Second)
	_, err := os.Stat(mark)
	require.ErrorIs(t, err, os.ErrNotExist, "the child went on after the timeout")
}

func TestForeachStopOnStartsNoOther(t *testing.T) {
	foreachTestSet(t, 1, "first-error", 5*time.Second)
	r := runForeach(context.Background(), []string{"1", "0", "0"}, "exit {pk}")
	require.Equal(t, 1, r[0].ExitCode)
	require.True(t, r[1].skipped)
	require.True(t, r[2].skipped)
}

func TestForeachFlagsCheck(t *testing.T) {
	foreachTestSet(t, 0, "", time.Second)
	require.Error(t, foreachFlagsCheck())
	foreachParallel, foreachStopOn = 1, "first-eror"
	require.Error(t, foreachFlagsCheck())
	foreachStopOn = "first-success"
	require.NoError(t, foreachFlagsCheck())
}
