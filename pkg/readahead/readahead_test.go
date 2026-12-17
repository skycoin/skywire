package readahead

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// readerTest is a file in memory that counts the bytes read from it and
// fails reads at or past failAt when failAt is set.
type readerTest struct {
	data   []byte
	read   atomic.Int64
	mu     sync.Mutex
	failAt int64
}

func (rt *readerTest) ReadAt(b []byte, off int64) (int, error) {
	rt.mu.Lock()
	failAt := rt.failAt
	rt.mu.Unlock()
	if failAt > 0 && off+int64(len(b)) > failAt {
		return 0, errors.New("link lost")
	}
	if off >= int64(len(rt.data)) {
		return 0, io.EOF
	}
	n := copy(b, rt.data[off:])
	rt.read.Add(int64(n))
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func readerTestNew(t *testing.T, size int) *readerTest {
	rt := &readerTest{data: make([]byte, size)}
	_, err := rand.Read(rt.data)
	require.NoError(t, err)
	return rt
}

func readAll(t *testing.T, r *Reader, piece int) []byte {
	var got []byte
	b := make([]byte, piece)
	for off := int64(0); ; {
		n, err := r.ReadAt(context.Background(), b, off)
		got = append(got, b[:n]...)
		off += int64(n)
		if errors.Is(err, io.EOF) {
			return got
		}
		require.NoError(t, err)
	}
}

func TestReaderSequential(t *testing.T) {
	for _, size := range []int{0, 1, Chunk - 1, Chunk, 3*Chunk + 7, 20 << 20} {
		rt := readerTestNew(t, size)
		got := readAll(t, New(rt.ReadAt), 128<<10)
		require.True(t, bytes.Equal(rt.data, got), "size %d", size)
	}
}

func TestReaderRandomReadsNoWindow(t *testing.T) {
	rt := readerTestNew(t, 8<<20)
	r := New(rt.ReadAt)
	b := make([]byte, 4096)
	for _, off := range []int64{6 << 20, 100, 3 << 20, 1 << 20, 5 << 20} {
		n, err := r.ReadAt(context.Background(), b, off)
		require.NoError(t, err)
		require.Equal(t, rt.data[off:off+int64(n)], b[:n])
	}
	require.EqualValues(t, 5*4096, rt.read.Load(), "random reads fetched nothing ahead")
}

func TestReaderErrorDropsWindow(t *testing.T) {
	rt := readerTestNew(t, 8<<20)
	r := New(rt.ReadAt)
	b := make([]byte, 128<<10)
	for off := int64(0); off < 1<<20; off += int64(len(b)) {
		_, err := r.ReadAt(context.Background(), b, off)
		require.NoError(t, err)
	}
	// Chunks requested past 1 MiB fail, and the error reaches the reader.
	r.Drop()
	rt.mu.Lock()
	rt.failAt = 2 << 20
	rt.mu.Unlock()
	var err error
	for off := int64(1 << 20); off < 4<<20 && err == nil; off += int64(len(b)) {
		_, err = r.ReadAt(context.Background(), b, off)
	}
	require.Error(t, err)
	r.mu.Lock()
	require.Empty(t, r.parts, "the error dropped the window")
	r.mu.Unlock()

	// With the link back, reads return the file again.
	rt.mu.Lock()
	rt.failAt = 0
	rt.mu.Unlock()
	require.True(t, bytes.Equal(rt.data, readAll(t, r, len(b))))
}
