package rewardsserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Readers who ask together share one run of the command.
func TestSharedOutputRunsOnce(t *testing.T) {
	var runs atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			out, err := sharedOutput(t.Name(), func() ([]byte, error) { runs.Add(1); return []byte("x"), nil })
			if err != nil || string(out) != "x" {
				t.Errorf("%q %v", out, err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, runs.Load())
}

func TestHeavyPageLimit(t *testing.T) {
	var now, most atomic.Int32
	h := heavyPage(2, func(http.ResponseWriter, *http.Request) {
		most.Store(max(most.Load(), now.Add(1)))
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
	})
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)) })
	}
	wg.Wait()
	require.LessOrEqual(t, most.Load(), int32(2))
}

// The log is shown line by line up to the one that says finished, and a log
// that never gets there is not followed for ever.
func TestFollowLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	require.NoError(t, os.WriteFile(path, []byte("a\nb\nhal"), 0o600))
	shown := make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		followLog(t.Context(), path, time.Millisecond, time.Minute, func(b []byte) { shown <- string(b) })
	}()
	require.Equal(t, "a\nb\n", <-shown)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec
	require.NoError(t, err)
	_, err = f.WriteString("f\nfinished Sun\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	<-done
	require.Equal(t, "half\nfinished Sun\n", <-shown)

	require.NoError(t, os.WriteFile(path, []byte("a\n"), 0o600))
	followLog(context.Background(), path, time.Millisecond, 20*time.Millisecond, func([]byte) {})
}

func TestVerifyAddressIsNew(t *testing.T) {
	require.NotEqual(t, generateVerifyAddress(), generateVerifyAddress())
}
