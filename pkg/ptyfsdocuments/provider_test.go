package ptyfsdocuments

import (
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// sftpServerDial returns a dial func serving the local filesystem over an
// in-memory pipe, and counts the dials.
func sftpServerDial(t *testing.T, dials *int) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		*dials++
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		return client, nil
	}
}

func providerWithRoot(t *testing.T, readOnly bool) (*Provider, string, string, *int) {
	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	p := NewProvider()
	changed := make(chan struct{}, 4)
	p.RootsChangedNotify(func() { changed <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	dials := new(int)
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/data/peer", RemoteRoot: dir, ReadOnly: readOnly}
	go func() {
		defer close(done)
		require.NoError(t, p.RootRun(ctx, m, sftpServerDial(t, dials)))
	}()
	<-changed
	t.Cleanup(func() {
		cancel()
		<-done
		<-changed
		require.Empty(t, p.Roots())
		require.Equal(t, uint64(2), p.RootsGeneration())
	})
	require.Equal(t, uint64(1), p.RootsGeneration())
	roots := p.Roots()
	require.Len(t, roots, 1)
	require.Equal(t, pk.String()+":"+dir, roots[0].Summary)
	return p, roots[0].DocumentID, dir, dials
}

func TestProviderDocuments(t *testing.T) {
	p, top, dir, dials := providerWithRoot(t, false)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o750))

	d, err := p.Document(top)
	require.NoError(t, err)
	require.True(t, d.Dir)
	require.Equal(t, "peer", d.Name)

	kids, err := p.Children(top)
	require.NoError(t, err)
	require.Len(t, kids, 2)

	f, err := p.Open(top+"a.txt", "r")
	require.NoError(t, err)
	b := make([]byte, 16)
	n, err := f.ReadAt(b, 0)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, "hello", string(b[:n]))
	require.NoError(t, f.Close())

	id, err := p.Create(top+"sub", "new.txt", false)
	require.NoError(t, err)
	require.True(t, p.IsChild(top+"sub", id))
	require.True(t, p.IsChild(top, id))
	require.False(t, p.IsChild(top+"su", id))
	f, err = p.Open(id, "w")
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("written"), 0)
	require.NoError(t, err)
	require.NoError(t, f.Sync())
	size, err := f.Size()
	require.NoError(t, err)
	require.EqualValues(t, 7, size)
	require.NoError(t, f.Close())
	got, err := os.ReadFile(filepath.Join(dir, "sub", "new.txt")) //nolint:gosec // the test's own temp dir
	require.NoError(t, err)
	require.Equal(t, "written", string(got))

	id, err = p.Rename(id, "renamed.txt")
	require.NoError(t, err)
	require.Equal(t, top+"sub/renamed.txt", id)
	require.FileExists(t, filepath.Join(dir, "sub", "renamed.txt"))

	_, err = p.Open(top+"../../etc/passwd", "r")
	require.Error(t, err, "a path cannot climb out of the remote root")

	require.NoError(t, p.Delete(top+"sub"))
	require.NoDirExists(t, filepath.Join(dir, "sub"))
	require.Equal(t, 1, *dials)
}

// A client keeps its old listing after a delete or rename until the provider
// says the parent changed, so the deleted file stayed in the Files app.
func TestProviderChangesNotifyParent(t *testing.T) {
	p, top, dir, _ := providerWithRoot(t, false)
	changedIDs := make(chan string, 16)
	p.ChildrenChangedNotify(func(id string) { changedIDs <- id })
	changed := func() string {
		select {
		case id := <-changedIDs:
			return id
		case <-time.After(5 * time.Second):
			return "no change notified"
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o750))

	require.NoError(t, p.Delete(top+"a.jpg"))
	require.Equal(t, top, changed())

	id, err := p.Create(top+"sub", "b.txt", false)
	require.NoError(t, err)
	require.Equal(t, top+"sub", changed())

	id, err = p.Rename(id, "c.txt")
	require.NoError(t, err)
	require.Equal(t, top+"sub", changed())

	f, err := p.Open(id, "w")
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("written"), 0)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Equal(t, top+"sub", changed())

	f, err = p.Open(id, "r")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Error(t, p.Delete(top+"missing"))
	select {
	case id := <-changedIDs:
		t.Fatalf("reading or a failed delete notified %q", id)
	default:
	}
}

func TestProviderReadOnly(t *testing.T) {
	p, top, dir, _ := providerWithRoot(t, true)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600))
	_, err := p.Create(top, "b", false)
	require.Error(t, err)
	_, err = p.Open(top+"a.txt", "rw")
	require.Error(t, err)
	require.Error(t, p.Delete(top+"a.txt"))
	require.False(t, p.Roots()[0].Writable)
}

func TestProviderSessionRedial(t *testing.T) {
	p, top, _, dials := providerWithRoot(t, false)
	_, err := p.Children(top)
	require.NoError(t, err)
	r, _, err := p.resolve(top)
	require.NoError(t, err)
	r.mu.Lock()
	_ = r.client.Close() //nolint:errcheck
	r.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	_, err = p.Children(top)
	require.NoError(t, err)
	require.Equal(t, 2, *dials)
}

func TestProviderSessionUpgradeToSkynet(t *testing.T) {
	old := sessionUpgradeWaitMin
	sessionUpgradeWaitMin = 0
	t.Cleanup(func() { sessionUpgradeWaitMin = old })

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600))
	pk, _ := cipher.GenerateKeyPair()
	p := NewProvider()
	changed := make(chan struct{}, 16)
	p.RootsChangedNotify(func() { changed <- struct{}{} })
	var mu sync.Mutex
	skynetUp := false
	dial := func() (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		mu.Lock()
		defer mu.Unlock()
		if skynetUp {
			return ConnTransport{ReadWriteCloser: client, Transport: visorconfig.PtyFsMountTransportSkynet}, nil
		}
		return ConnTransport{ReadWriteCloser: client, Transport: visorconfig.PtyFsMountTransportDmsg}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/data/peer", RemoteRoot: dir, Transport: visorconfig.PtyFsMountTransportAuto}
	go func() {
		defer close(done)
		require.NoError(t, p.RootRun(ctx, m, dial))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	<-changed
	top := p.Roots()[0].DocumentID

	f, err := p.Open(top+"a.txt", "r")
	require.NoError(t, err)
	<-changed
	require.Equal(t, "over dmsg, "+pk.String()+":"+dir, p.Roots()[0].Summary)
	r, _, err := p.resolve(top)
	require.NoError(t, err)
	r.mu.Lock()
	dmsgClient := r.client
	r.mu.Unlock()

	// While skynet is down the session stays on dmsg.
	_, err = p.Children(top)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !r.upgrading
	}, time.Second, time.Millisecond)
	require.Equal(t, dmsgClient, r.client)

	mu.Lock()
	skynetUp = true
	mu.Unlock()
	r.mu.Lock()
	r.upgradeAt = time.Time{}
	r.mu.Unlock()
	_, err = p.Children(top)
	require.NoError(t, err)
	<-changed
	require.Equal(t, "over skynet, "+pk.String()+":"+dir, p.Roots()[0].Summary)

	// The file opened on dmsg still reads, and its close closes the dmsg session.
	b := make([]byte, 5)
	_, err = f.ReadAt(b, 0)
	require.NoError(t, err)
	require.Equal(t, "hello", string(b))
	require.NoError(t, f.Close())
	require.Eventually(t, func() bool {
		_, err := dmsgClient.Getwd()
		return err != nil
	}, time.Second, time.Millisecond, "the retired dmsg session is closed")
	_, err = p.Children(top)
	require.NoError(t, err)
}

// A saved mount restored at visor start can reach skynet before the direct
// transport to the peer is up, and then gets a route through other visors.
// It moves to the direct transport once that is up.
func TestProviderSessionUpgradeRouteToDirect(t *testing.T) {
	old := sessionUpgradeWaitMin
	sessionUpgradeWaitMin = 0
	t.Cleanup(func() { sessionUpgradeWaitMin = old })

	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	p := NewProvider()
	changed := make(chan struct{}, 16)
	p.RootsChangedNotify(func() { changed <- struct{}{} })
	var mu sync.Mutex
	routedNow := true
	dial := func() (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		mu.Lock()
		defer mu.Unlock()
		return ConnTransport{ReadWriteCloser: client, Transport: visorconfig.PtyFsMountTransportSkynet, Routed: routedNow}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/data/peer", RemoteRoot: dir}
	go func() {
		defer close(done)
		require.NoError(t, p.RootRun(ctx, m, dial))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	<-changed
	top := p.Roots()[0].DocumentID
	r, _, err := p.resolve(top)
	require.NoError(t, err)
	upgradeDue := func() {
		r.mu.Lock()
		r.upgradeAt = time.Time{}
		r.mu.Unlock()
	}
	upgradeDone := func() {
		require.Eventually(t, func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return !r.upgrading
		}, time.Second, time.Millisecond)
	}

	_, err = p.Children(top)
	require.NoError(t, err)
	<-changed
	require.Equal(t, "over skynet route, "+pk.String()+":"+dir, p.Roots()[0].Summary)
	r.mu.Lock()
	routedClient := r.client
	r.mu.Unlock()

	// Another route is no better: the session stays.
	upgradeDue()
	_, err = p.Children(top)
	require.NoError(t, err)
	upgradeDone()
	r.mu.Lock()
	require.Equal(t, routedClient, r.client)
	r.mu.Unlock()

	mu.Lock()
	routedNow = false
	mu.Unlock()
	upgradeDue()
	_, err = p.Children(top)
	require.NoError(t, err)
	<-changed
	require.Equal(t, "over skynet, "+pk.String()+":"+dir, p.Roots()[0].Summary)
	require.Eventually(t, func() bool {
		_, err := routedClient.Getwd()
		return err != nil
	}, time.Second, time.Millisecond, "the routed session is closed")

	// A direct session does not dial again.
	r.mu.Lock()
	directClient := r.client
	r.mu.Unlock()
	upgradeDue()
	_, err = p.Children(top)
	require.NoError(t, err)
	r.mu.Lock()
	require.False(t, r.upgrading)
	require.Equal(t, directClient, r.client)
	r.mu.Unlock()
}

// rootServe serves dir as a root of p with dial until the test ends.
func rootServe(t *testing.T, p *Provider, mountDir, dir string, dial func() (io.ReadWriteCloser, error)) string {
	pk, _ := cipher.GenerateKeyPair()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m := visorconfig.PtyFsMount{PK: pk, Dir: mountDir, RemoteRoot: dir, Transport: visorconfig.PtyFsMountTransportDmsg}
	go func() {
		defer close(done)
		require.NoError(t, p.RootRun(ctx, m, dial))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	require.Eventually(t, func() bool {
		for _, r := range p.Roots() {
			if r.Title == "Skywire "+filepath.Base(mountDir) {
				return true
			}
		}
		return false
	}, time.Second, time.Millisecond)
	r, _, err := p.resolve(url.PathEscape(mountDir) + "/")
	require.NoError(t, err)
	return r.id + "/"
}

func waitsShorten(t *testing.T) {
	oldCall, oldStall := providerCallWait, sessionStallWait
	providerCallWait, sessionStallWait = 200*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { providerCallWait, sessionStallWait = oldCall, oldStall })
}

// A dial slower than the Files app waits must not hold a provider call past
// providerCallWait, nor hold up calls on another root. The listing arrives
// later through ChildrenChangedNotify.
func TestProviderSlowDialBounded(t *testing.T) {
	waitsShorten(t)
	p := NewProvider()
	changedIDs := make(chan string, 4)
	p.ChildrenChangedNotify(func(id string) { changedIDs <- id })

	slowDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(slowDir, "a.txt"), []byte("x"), 0o600))
	dialRelease := make(chan struct{})
	var dialsMu sync.Mutex
	slowDials := 0
	slowTop := rootServe(t, p, "/data/slow", slowDir, func() (io.ReadWriteCloser, error) {
		dialsMu.Lock()
		slowDials++
		dialsMu.Unlock()
		<-dialRelease // stands in for a 30 s dmsg dial
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		return client, nil
	})
	fastDials := 0
	fastTop := rootServe(t, p, "/data/fast", t.TempDir(), sftpServerDial(t, &fastDials))

	start := time.Now()
	docs, err := p.Children(slowTop)
	require.ErrorIs(t, err, ErrLoading)
	require.Empty(t, docs)
	_, err = p.Document(slowTop + "a.txt")
	require.Error(t, err)
	_, err = p.Open(slowTop+"a.txt", "r")
	require.Error(t, err)
	require.Less(t, time.Since(start), 3*providerCallWait+time.Second)

	// The dial does not hold the root's lock, which file closes and other
	// calls on the root take.
	slowRoot, _, err := p.resolve(slowTop)
	require.NoError(t, err)
	require.True(t, slowRoot.mu.TryLock(), "a dial holds the root lock")
	slowRoot.mu.Unlock()

	// The top answers without the peer, so the picker can open the root.
	d, err := p.Document(slowTop)
	require.NoError(t, err)
	require.True(t, d.Dir)

	// Another root, and the root list, do not wait on the slow dial.
	start = time.Now()
	_, err = p.Children(fastTop)
	require.NoError(t, err)
	require.Len(t, p.Roots(), 2)
	require.Less(t, time.Since(start), providerCallWait)

	close(dialRelease)
	select {
	case id := <-changedIDs:
		require.Equal(t, slowTop, id)
	case <-time.After(5 * time.Second):
		t.Fatal("no children changed notice after the dial finished")
	}
	docs, err = p.Children(slowTop)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	require.Equal(t, "a.txt", docs[0].Name)
	dialsMu.Lock()
	require.Equal(t, 1, slowDials, "calls during a dial share it")
	dialsMu.Unlock()
}

// stallConn stops passing bytes to the sftp server while stalled is closed,
// as a dmsg stream does when it hangs without an error.
type stallConn struct {
	net.Conn
	stalled <-chan struct{}
	ended   <-chan struct{}
}

func (c stallConn) Read(b []byte) (int, error) {
	select {
	case <-c.stalled:
		<-c.ended
		return 0, io.EOF
	default:
	}
	return c.Conn.Read(b)
}

// A session that stops answering is dropped, and the next call dials again.
func TestProviderStalledSessionDropped(t *testing.T) {
	waitsShorten(t)
	dir := t.TempDir()
	stalled := make(chan struct{})
	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })
	var mu sync.Mutex
	dials := 0
	p := NewProvider()
	top := rootServe(t, p, "/data/peer", dir, func() (io.ReadWriteCloser, error) {
		mu.Lock()
		dials++
		stall := stalled
		if dials > 1 {
			stall = make(chan struct{})
		}
		mu.Unlock()
		client, server := net.Pipe()
		srv, err := sftp.NewServer(stallConn{Conn: server, stalled: stall, ended: ended})
		require.NoError(t, err)
		go srv.Serve() //nolint:errcheck
		return client, nil
	})
	_, err := p.Children(top)
	require.NoError(t, err)
	r, _, err := p.resolve(top)
	require.NoError(t, err)
	r.mu.Lock()
	stalledClient := r.client
	r.mu.Unlock()

	close(stalled)
	_, err = p.Children(top)
	require.ErrorIs(t, err, ErrLoading)
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.stallChecking) == 0 && r.client != stalledClient
	}, 5*time.Second, 10*time.Millisecond, "the stalled session is dropped")

	// The listing left on the stalled session retries on a new session.
	require.Eventually(t, func() bool {
		_, err := p.Children(top)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	mu.Lock()
	require.Equal(t, 2, dials)
	mu.Unlock()
}

// sftpListDenied refuses to list the folders in denied, as Android does for
// an app, and answers "." with wd.
type sftpListDenied struct {
	sftp.FileLister
	denied map[string]bool
	wd     string
}

func (l sftpListDenied) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method == "List" && l.denied[r.Filepath] {
		return nil, &os.PathError{Op: "open", Path: r.Filepath, Err: syscall.EACCES}
	}
	return l.FileLister.Filelist(r)
}

func (l sftpListDenied) RealPath(p string) (string, error) {
	if p == "." || p == "" {
		return l.wd, nil
	}
	return path.Clean("/" + p), nil
}

// remoteRootAndroidFiles is an Android app's own files, its working folder.
const remoteRootAndroidFiles = "/data/user/0/com.skycoin.skywire.term/files"

// TestProviderRemoteRootFallback checks that a root of "/" on a peer that may
// not list it shows the peer's shared storage, as on Android, else its
// working folder.
func TestProviderRemoteRootFallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		denied       bool
		shared       bool
		sharedDenied bool
		wd           string
		want         string
	}{
		{"android", true, true, false, remoteRootAndroidFiles, remoteRootAndroidShared},
		{"listable root", false, true, false, remoteRootAndroidFiles, "/"},
		{"shared storage denied", true, true, true, remoteRootAndroidFiles, remoteRootAndroidFiles},
		{"no shared storage", true, false, false, remoteRootAndroidFiles, remoteRootAndroidFiles},
		{"working folder is root", true, false, false, "/", "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handlers := sftp.InMemHandler()
			denied := map[string]bool{"/": tc.denied, remoteRootAndroidShared: tc.sharedDenied}
			handlers.FileList = sftpListDenied{FileLister: handlers.FileList, denied: denied, wd: tc.wd}
			dial := func() (io.ReadWriteCloser, error) {
				client, server := net.Pipe()
				go sftp.NewRequestServer(server, handlers).Serve() //nolint:errcheck
				return client, nil
			}
			rwc, err := dial()
			require.NoError(t, err)
			c, err := sftp.NewClientPipe(rwc, rwc)
			require.NoError(t, err)
			for _, dir := range []string{remoteRootAndroidShared, remoteRootAndroidFiles} {
				if dir == remoteRootAndroidShared && !tc.shared {
					continue
				}
				require.NoError(t, c.MkdirAll(dir))
				f, err := c.Create(dir + "/photo.jpg")
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}
			require.NoError(t, c.Close())
			p := NewProvider()
			id := rootServe(t, p, "/data/peer", "/", dial)
			docs, err := p.Children(id)
			if tc.want != "/" {
				require.NoError(t, err)
				require.Len(t, docs, 1)
				require.Equal(t, "photo.jpg", docs[0].Name)
			}
			r, _, err := p.resolve(id)
			require.NoError(t, err)
			r.mu.Lock()
			defer r.mu.Unlock()
			require.Equal(t, tc.want, r.remoteRoot)
		})
	}
}
