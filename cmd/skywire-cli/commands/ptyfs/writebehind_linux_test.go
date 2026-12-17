//go:build linux && !android

package cliptyfs

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSftpHandleWriteBehind writes a file in FUSE sized writes and checks
// that Getattr and Read wait for the writes in flight.
func TestSftpHandleWriteBehind(t *testing.T) {
	h, _, _ := readAheadTestHandle(t, 0, os.O_RDWR)
	data := make([]byte, 5*mountMaxWrite+777)
	_, err := rand.Read(data)
	require.NoError(t, err)
	for off := 0; off < len(data); off += mountMaxWrite {
		b := data[off:min(off+mountMaxWrite, len(data))]
		n, errno := h.Write(context.Background(), b, int64(off))
		require.Equal(t, syscall.Errno(0), errno)
		require.EqualValues(t, len(b), n)
	}
	h.root.writesDrain(h.path)
	fi, err := os.Stat(h.path)
	require.NoError(t, err)
	require.EqualValues(t, len(data), fi.Size(), "writesDrain waits for the writes in flight")

	patch := []byte("patched")
	_, errno := h.Write(context.Background(), patch, 100)
	require.Equal(t, syscall.Errno(0), errno)
	copy(data[100:], patch)
	require.Equal(t, data[0:readAheadTestPiece], readAheadTestRead(t, h, 0), "a read waits for the writes")
	require.Equal(t, syscall.Errno(0), h.Flush(context.Background()))
	require.Equal(t, syscall.Errno(0), h.Release(context.Background()))
	got, err := os.ReadFile(filepath.Clean(h.path))
	require.NoError(t, err)
	require.Equal(t, data, got)
}

// TestSftpHandleWriteBehindError checks that a write that fails after Write
// returned is reported by Flush and Release.
func TestSftpHandleWriteBehindError(t *testing.T) {
	h, _, _ := readAheadTestHandle(t, 0, os.O_WRONLY)
	_, errno := h.Write(context.Background(), []byte("held back"), 0)
	require.Equal(t, syscall.Errno(0), errno)
	h.mu.Lock()
	require.NoError(t, h.f.Close(), "the remote handle goes away under the held write")
	h.mu.Unlock()
	require.NotEqual(t, syscall.Errno(0), h.Flush(context.Background()))
	require.NotEqual(t, syscall.Errno(0), h.Release(context.Background()))
}
