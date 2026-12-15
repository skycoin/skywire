package ptyfsdocuments

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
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
	})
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
	_, err = dmsgClient.Getwd()
	require.Error(t, err, "the retired dmsg session is closed")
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
	_, err = routedClient.Getwd()
	require.Error(t, err, "the routed session is closed")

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
