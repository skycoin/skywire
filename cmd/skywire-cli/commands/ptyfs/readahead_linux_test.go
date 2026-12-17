//go:build linux && !android

package cliptyfs

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
)

// readAheadTestHandle opens a random file of size bytes on an in-process
// peer. received counts the bytes the peer sent back.
func readAheadTestHandle(t *testing.T, size int, flags int) (*sftpHandle, []byte, *atomic.Int64) {
	remote := t.TempDir()
	data := make([]byte, size)
	_, err := rand.Read(data)
	require.NoError(t, err)
	file := filepath.Join(remote, "r.bin")
	require.NoError(t, os.WriteFile(file, data, 0o600))
	var received atomic.Int64
	dial := func() (io.ReadWriteCloser, error) {
		client, local := net.Pipe()
		peer, server := net.Pipe()
		t.Cleanup(func() { _ = client.Close(); _ = peer.Close() }) //nolint:errcheck
		srv, err := sftp.NewServer(server)
		if err != nil {
			return nil, err
		}
		go srv.Serve()                              //nolint:errcheck
		go func() { _, _ = io.Copy(peer, local) }() //nolint:errcheck
		go func() {
			buf := make([]byte, 64<<10)
			for {
				n, err := peer.Read(buf)
				if err != nil {
					_ = local.Close() //nolint:errcheck
					return
				}
				received.Add(int64(n))
				if _, err := local.Write(buf[:n]); err != nil {
					return
				}
			}
		}()
		return client, nil
	}
	r := &sftpRoot{remoteRoot: remote, dial: dial}
	_, _, err = r.session()
	require.NoError(t, err)
	t.Cleanup(r.close)
	h, err := r.openFile(file, flags)
	require.NoError(t, err)
	t.Cleanup(func() { h.Release(context.Background()) }) //nolint:errcheck
	return h, data, &received
}

// readAheadTestPiece is the size of a kernel readahead request.
const readAheadTestPiece = 128 << 10

func readAheadTestRead(t *testing.T, h *sftpHandle, off int64) []byte {
	res, errno := h.Read(context.Background(), make([]byte, readAheadTestPiece), off)
	require.Equal(t, syscall.Errno(0), errno)
	b, status := res.Bytes(nil)
	require.True(t, status.Ok())
	return b
}

// TestSftpHandleReadAheadSequential checks that sequential reads, including
// the kernel's two readahead requests arriving swapped, return the file and
// that the handle asks the peer for more than the reader took.
func TestSftpHandleReadAheadSequential(t *testing.T) {
	const size = 5<<20 + 12345
	const piece = readAheadTestPiece
	h, data, received := readAheadTestHandle(t, size, os.O_RDONLY)
	var got []byte
	for off := int64(0); off < size; off += 2 * piece {
		second := readAheadTestRead(t, h, off+piece)
		first := readAheadTestRead(t, h, off)
		got = append(append(got, first...), second...)
		if off == 4*piece {
			require.Eventually(t, func() bool { return received.Load() > off+2*piece+readAheadMax/4 },
				5*time.Second, 10*time.Millisecond, "the handle did not read ahead")
		}
	}
	require.Equal(t, data, got)
	require.Empty(t, readAheadTestRead(t, h, size), "read past the end")
}

// TestSftpHandleReadAheadRandomAndWrite checks random reads, concurrent
// reads, and that a write is seen by the next read.
func TestSftpHandleReadAheadRandomAndWrite(t *testing.T) {
	const size = 3 << 20
	h, data, _ := readAheadTestHandle(t, size, os.O_RDWR)
	for _, off := range []int64{0, 128 << 10, 256 << 10, 2 << 20, 77, size - 100, 384 << 10} {
		want := data[off:min(off+128<<10, size)]
		require.Equal(t, want, readAheadTestRead(t, h, off), "offset %d", off)
	}
	var wg sync.WaitGroup
	for off := int64(0); off < size; off += 64 << 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, errno := h.Read(context.Background(), make([]byte, 64<<10), off)
			if errno == 0 {
				b, _ := res.Bytes(nil)
				if string(b) != string(data[off:off+64<<10]) {
					t.Errorf("concurrent read at %d returned other bytes", off)
				}
			}
		}()
	}
	wg.Wait()
	patch := []byte("written after the read ahead")
	n, errno := h.Write(context.Background(), patch, 512<<10)
	require.Equal(t, syscall.Errno(0), errno)
	require.EqualValues(t, len(patch), n)
	copy(data[512<<10:], patch)
	require.Equal(t, data[512<<10:640<<10], readAheadTestRead(t, h, 512<<10))
}
