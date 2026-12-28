package ptyfsdocuments

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// linkDelayed is one direction of a link that delivers every write delay
// after it was made, without blocking the writer, as a long path does.
type linkDelayed struct {
	pw     *io.PipeWriter
	queue  chan linkChunk
	delay  time.Duration
	writes *atomic.Int64
}

type linkChunk struct {
	b  []byte
	at time.Time
}

func linkDelayedNew(delay time.Duration, writes *atomic.Int64) (*linkDelayed, *io.PipeReader) {
	pr, pw := io.Pipe()
	l := &linkDelayed{pw: pw, queue: make(chan linkChunk, 1<<16), delay: delay, writes: writes}
	go func() {
		for c := range l.queue {
			time.Sleep(time.Until(c.at))
			if _, err := pw.Write(c.b); err != nil {
				return
			}
		}
		_ = pw.Close() //nolint:errcheck
	}()
	return l, pr
}

func (l *linkDelayed) Write(b []byte) (int, error) {
	l.writes.Add(1)
	l.queue <- linkChunk{b: append([]byte(nil), b...), at: time.Now().Add(l.delay)}
	return len(b), nil
}

// endDelayed is one end of the delayed link.
type endDelayed struct {
	r    *io.PipeReader
	w    *linkDelayed
	once sync.Once
}

func (e *endDelayed) Read(b []byte) (int, error)  { return e.r.Read(b) }
func (e *endDelayed) Write(b []byte) (int, error) { return e.w.Write(b) }
func (e *endDelayed) Close() error {
	e.once.Do(func() { close(e.w.queue) })
	return e.r.Close()
}

// sftpDelayedDial serves the local filesystem over a link with rtt round
// trip time, and counts the sftp requests the client sends.
func sftpDelayedDial(t *testing.T, rtt time.Duration, requests *atomic.Int64) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		toServer, serverReads := linkDelayedNew(rtt/2, requests)
		toClient, clientReads := linkDelayedNew(rtt/2, new(atomic.Int64))
		srv, err := sftp.NewServer(&endDelayed{r: serverReads, w: toClient})
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		return &endDelayed{r: clientReads, w: toServer}, nil
	}
}

func providerDelayed(t *testing.T, rtt time.Duration, requests *atomic.Int64) (*Provider, string, string) {
	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	p := NewProvider()
	changed := make(chan struct{}, 4)
	p.RootsChangedNotify(func() { changed <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/data/peer", RemoteRoot: dir}
	go func() {
		defer close(done)
		require.NoError(t, p.RootRun(ctx, m, sftpDelayedDial(t, rtt, requests)))
	}()
	<-changed
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return p, p.Roots()[0].DocumentID, dir
}

// fileCopy writes data to id in chunk sized WriteAt calls, as the Android
// proxy file descriptor callbacks do, then reads it back the same way.
func fileCopy(t *testing.T, p *Provider, id string, data []byte, chunk int) (time.Duration, time.Duration) {
	start := time.Now()
	f, err := p.Open(id, "w")
	require.NoError(t, err)
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		n, err := f.WriteAt(data[off:end], int64(off))
		require.NoError(t, err)
		require.Equal(t, end-off, n)
	}
	require.NoError(t, f.Close())
	write := time.Since(start)

	start = time.Now()
	f, err = p.Open(id, "r")
	require.NoError(t, err)
	got := make([]byte, 0, len(data))
	b := make([]byte, chunk)
	for off := int64(0); ; {
		n, err := f.ReadAt(b, off)
		got = append(got, b[:n]...)
		off += int64(n)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())
	require.True(t, bytes.Equal(data, got), "read back what was written")
	return write, time.Since(start)
}

// TestFileCopyDelayedLink copies a file through a provider over a link with
// a 100 ms round trip, 256 KB or with PTYFS_COPY_FULL set 1.3 MB. One sftp
// call per 4 KB chunk took 6.4 s each way for 256 KB.
func TestFileCopyDelayedLink(t *testing.T) {
	const rtt = 100 * time.Millisecond
	size := 256 << 10
	if os.Getenv("PTYFS_COPY_FULL") != "" {
		size = 1300 << 10
	}
	data := make([]byte, size)
	_, _ = rand.Read(data) //nolint:errcheck
	for _, chunk := range []int{4 << 10, 64 << 10} {
		var requests atomic.Int64
		p, top, dir := providerDelayed(t, rtt, &requests)
		id, err := p.Create(top, "copy.bin", false)
		require.NoError(t, err)
		requests.Store(0)
		write, read := fileCopy(t, p, id, data, chunk)
		got, err := os.ReadFile(filepath.Join(dir, "copy.bin")) //nolint:gosec // the test's own temp dir
		require.NoError(t, err)
		require.True(t, bytes.Equal(data, got))
		t.Logf("%d KB in %d KB chunks over a %s rtt: write %s (%.0f KB/s), read %s (%.0f KB/s), %d client writes",
			size>>10, chunk>>10, rtt, write.Round(time.Millisecond), float64(size>>10)/write.Seconds(),
			read.Round(time.Millisecond), float64(size>>10)/read.Seconds(), requests.Load())
		require.Less(t, write, 20*rtt, "writes are batched")
		require.Less(t, read, 20*rtt, "reads are read ahead")
	}
}

func TestFileWriteBehind(t *testing.T) {
	p, top, dir, _ := providerWithRoot(t, false)
	id, err := p.Create(top, "f", false)
	require.NoError(t, err)
	f, err := p.Open(id, "rw")
	require.NoError(t, err)

	_, err = f.WriteAt([]byte("hello"), 0)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte(" world"), 5)
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(dir, "f")) //nolint:gosec // the test's own temp dir
	require.NoError(t, err)
	require.Empty(t, got, "sequential writes are held back")

	// A write at a gap sends the buffer first.
	_, err = f.WriteAt([]byte("!"), 20)
	require.NoError(t, err)
	got, err = os.ReadFile(filepath.Join(dir, "f")) //nolint:gosec // the test's own temp dir
	require.NoError(t, err)
	require.Equal(t, "hello world", string(got))

	// A read sees the held back write.
	b := make([]byte, 32)
	n, err := f.ReadAt(b, 0)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, "hello world\x00\x00\x00\x00\x00\x00\x00\x00\x00!", string(b[:n]))

	// A write drops the read-ahead window.
	_, err = f.WriteAt([]byte("HELLO"), 0)
	require.NoError(t, err)
	n, err = f.ReadAt(b[:5], 0)
	require.NoError(t, err)
	require.Equal(t, "HELLO", string(b[:n]))

	size, err := f.Size()
	require.NoError(t, err)
	require.EqualValues(t, 21, size)
	require.NoError(t, f.Close())
}

func TestFileWriteBehindErrorReported(t *testing.T) {
	p, top, _, _ := providerWithRoot(t, false)
	id, err := p.Create(top, "f", false)
	require.NoError(t, err)
	f, err := p.Open(id, "w")
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("held"), 0)
	require.NoError(t, err)
	require.NoError(t, f.f.Close(), "the remote handle goes away under the held write")
	_, err = f.WriteAt([]byte("next"), 100)
	require.Error(t, err, "the failed held write is reported by the next call")
	require.Error(t, f.Close())

	f, err = p.Open(id, "w")
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("held"), 0)
	require.NoError(t, err)
	require.NoError(t, f.f.Close())
	require.Error(t, f.Close(), "Close reports a failed held write")
}

func TestFileReadRandom(t *testing.T) {
	p, top, dir, _ := providerWithRoot(t, false)
	data := make([]byte, 3<<20)
	_, _ = rand.Read(data) //nolint:errcheck
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), data, 0o600))
	f, err := p.Open(top+"f", "r")
	require.NoError(t, err)
	b := make([]byte, 4096)
	for _, off := range []int64{2 << 20, 100, 3<<20 - 10, 1 << 20, 1<<20 + 4096, 1<<20 + 8192} {
		n, err := f.ReadAt(b, off)
		want := data[off:min(off+int64(len(b)), int64(len(data)))]
		require.Equal(t, len(want), n)
		require.Equal(t, want, b[:n])
		if n < len(b) {
			require.ErrorIs(t, err, io.EOF)
		} else {
			require.NoError(t, err)
		}
	}
	require.NoError(t, f.Close())
}

// TestFileReadSequentialDelayedLink reads a file in 128 KiB calls, the most
// Android's appfuse asks for at once (libappfuse kFuseMaxRead), over a link
// with a 150 ms round trip. PTYFS_READ_BENCH set reads 64 MiB at 60 and
// 150 ms three times each and logs the median.
func TestFileReadSequentialDelayedLink(t *testing.T) {
	size, rtts, runs := 8<<20, []time.Duration{150 * time.Millisecond}, 1
	if os.Getenv("PTYFS_READ_BENCH") != "" {
		size, rtts, runs = 64<<20, []time.Duration{60 * time.Millisecond, 150 * time.Millisecond}, 3
	}
	data := make([]byte, size)
	_, _ = rand.Read(data) //nolint:errcheck
	for _, rtt := range rtts {
		var times []time.Duration
		for range runs {
			p, top, dir := providerDelayed(t, rtt, new(atomic.Int64))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "r.bin"), data, 0o600))
			f, err := p.Open(top+"r.bin", "r")
			require.NoError(t, err)
			start := time.Now()
			got := make([]byte, 0, size)
			b := make([]byte, 128<<10)
			for off := int64(0); ; {
				n, err := f.ReadAt(b, off)
				got = append(got, b[:n]...)
				off += int64(n)
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
			}
			times = append(times, time.Since(start))
			require.NoError(t, f.Close())
			require.True(t, bytes.Equal(data, got), "read the file")
		}
		slices.Sort(times)
		median := times[len(times)/2]
		t.Logf("%d MiB over a %s rtt: median %s of %v, %.1f MB/s", size>>20, rtt, median.Round(time.Millisecond),
			times, float64(size)/1e6/median.Seconds())
	}
}

// TestFileWriteSequentialDelayedLink writes a file in 128 KiB calls over a
// link with a 150 ms round trip, timed up to Close. PTYFS_WRITE_BENCH set
// writes 64 MiB at 60 and 150 ms three times each and logs the median.
func TestFileWriteSequentialDelayedLink(t *testing.T) {
	size, rtts, runs := 8<<20, []time.Duration{150 * time.Millisecond}, 1
	if os.Getenv("PTYFS_WRITE_BENCH") != "" {
		size, rtts, runs = 64<<20, []time.Duration{60 * time.Millisecond, 150 * time.Millisecond}, 3
	}
	data := make([]byte, size)
	_, _ = rand.Read(data) //nolint:errcheck
	for _, rtt := range rtts {
		var times []time.Duration
		for range runs {
			p, top, dir := providerDelayed(t, rtt, new(atomic.Int64))
			id, err := p.Create(top, "w.bin", false)
			require.NoError(t, err)
			f, err := p.Open(id, "w")
			require.NoError(t, err)
			start := time.Now()
			for off := 0; off < size; off += 128 << 10 {
				_, err := f.WriteAt(data[off:min(off+128<<10, size)], int64(off))
				require.NoError(t, err)
			}
			require.NoError(t, f.Close())
			times = append(times, time.Since(start))
			got, err := os.ReadFile(filepath.Join(dir, "w.bin")) //nolint:gosec // the test's own temp dir
			require.NoError(t, err)
			require.True(t, bytes.Equal(data, got), "wrote the file")
		}
		slices.Sort(times)
		median := times[len(times)/2]
		t.Logf("%d MiB over a %s rtt: median %s of %v, %.1f MB/s", size>>20, rtt, median.Round(time.Millisecond),
			times, float64(size)/1e6/median.Seconds())
	}
}
