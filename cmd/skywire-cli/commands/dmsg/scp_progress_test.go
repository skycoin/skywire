package clidmsg

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSCPProgressLine(t *testing.T) {
	for _, l := range []string{
		scpProgressLine(0, 100<<20, 0),
		scpProgressLine(25<<20, 100<<20, 1<<20),
		scpProgressLine(1<<40, 1<<41, 1000),
		scpProgressLine(100, 100, 5),
	} {
		t.Log(l)
		require.LessOrEqual(t, len(l), scpProgressWidth)
	}
	l := scpProgressLine(25<<20, 100<<20, 1<<20)
	require.Contains(t, l, " 25% of ")
	require.Contains(t, l, "1m15s left")
}

func TestSCPProgressShow(t *testing.T) {
	var calls atomic.Int64
	var out strings.Builder
	stop := scpProgressShow(&out, 20, time.Millisecond, func() (int64, int64, error) {
		switch n := calls.Add(1); n {
		case 1:
			return 0, 0, errors.New("no running transfer")
		case 2:
			return 0, 0, nil
		default:
			return min(n, 1000), 1000, nil
		}
	})
	require.Eventually(t, func() bool { return calls.Load() > 5 }, 5*time.Second, time.Millisecond)
	stop()
	require.True(t, strings.HasPrefix(out.String(), "\r  0% of "), out.String())
	require.True(t, strings.HasSuffix(out.String(), strings.Repeat(" ", 20)+"\r"))
	for _, line := range strings.Split(out.String(), "\r") {
		require.LessOrEqual(t, len(line), 20)
	}
}
