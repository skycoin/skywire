package writebehind

import (
	"bytes"
	"crypto/rand"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writerTest is a file in memory that fails writes reaching failAt when
// failAt is set, and records the most writes in flight at once.
type writerTest struct {
	mu        sync.Mutex
	data      []byte
	failAt    int64
	delay     time.Duration
	inFlight  atomic.Int64
	flightMax atomic.Int64
}

func (wt *writerTest) WriteAt(b []byte, off int64) (int, error) {
	n := wt.inFlight.Add(1)
	defer wt.inFlight.Add(-1)
	for {
		m := wt.flightMax.Load()
		if n <= m || wt.flightMax.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(wt.delay)
	wt.mu.Lock()
	defer wt.mu.Unlock()
	if wt.failAt > 0 && off+int64(len(b)) > wt.failAt {
		return 0, errors.New("link lost")
	}
	if end := off + int64(len(b)); end > int64(len(wt.data)) {
		wt.data = append(wt.data, make([]byte, end-int64(len(wt.data)))...)
	}
	return copy(wt.data[off:], b), nil
}

func TestWriterSequential(t *testing.T) {
	wt := &writerTest{delay: 5 * time.Millisecond}
	w := New(wt.WriteAt)
	want := make([]byte, 6*WindowMax+123)
	_, err := rand.Read(want)
	require.NoError(t, err)
	for off := 0; off < len(want); off += 100 << 10 {
		b := want[off:min(off+100<<10, len(want))]
		n, err := w.WriteAt(b, int64(off))
		require.NoError(t, err)
		require.Equal(t, len(b), n)
	}
	require.NoError(t, w.Flush())
	require.True(t, bytes.Equal(want, wt.data))
	require.Greater(t, wt.flightMax.Load(), int64(1))
	require.LessOrEqual(t, wt.flightMax.Load(), int64(WindowMax/Chunk))
}

func TestWriterRandom(t *testing.T) {
	wt := &writerTest{}
	w := New(wt.WriteAt)
	_, err := w.WriteAt([]byte("hello world"), 0)
	require.NoError(t, err)
	_, err = w.WriteAt([]byte("W"), 6)
	require.NoError(t, err)
	// The jump drained the first write before taking the second.
	wt.mu.Lock()
	require.Equal(t, "hello world", string(wt.data))
	wt.mu.Unlock()
	require.NoError(t, w.Flush())
	require.Equal(t, "hello World", string(wt.data))
}

func TestWriterErrorAtFlush(t *testing.T) {
	wt := &writerTest{failAt: Chunk + 1}
	w := New(wt.WriteAt)
	b := make([]byte, 3*Chunk)
	_, err := w.WriteAt(b[:Chunk], 0)
	require.NoError(t, err)
	_, _ = w.WriteAt(b[Chunk:], Chunk) //nolint:errcheck // may or may not see the failure yet
	require.EqualError(t, w.Flush(), "link lost")
	require.EqualError(t, w.Flush(), "link lost")
	_, err = w.WriteAt(b, 0)
	require.EqualError(t, err, "link lost")
}

func TestWriterErrorOnTail(t *testing.T) {
	wt := &writerTest{failAt: 1}
	w := New(wt.WriteAt)
	_, err := w.WriteAt([]byte("short"), 0)
	require.NoError(t, err)
	require.EqualError(t, w.Flush(), "link lost")
}
