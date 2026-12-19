//go:build linux && !android

package cliptyfs

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestMountOwnerLookup(t *testing.T) {
	me, err := user.Current()
	require.NoError(t, err)
	for _, name := range []string{me.Username, me.Uid} {
		owner, err := mountOwnerLookup(name)
		require.NoError(t, err, name)
		require.Equal(t, me.Uid, strconv.FormatUint(uint64(owner.Uid), 10))
		require.Equal(t, me.Gid, strconv.FormatUint(uint64(owner.Gid), 10))
	}
	_, err = mountOwnerLookup("no-such-user-skywire-test")
	require.Error(t, err)
}

// TestMountLocalUserOwnsFiles mounts a local sftp server and checks who owns
// the mounted files: the user running the mount, or --local-user. The
// --local-user case needs root for allow_other, so run the whole test in a
// user namespace too: unshare -rm go test -run LocalUserOwnsFiles
func TestMountLocalUserOwnsFiles(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse")
	}
	root := os.Geteuid() == 0
	if _, err := exec.LookPath("fusermount"); err != nil && !root {
		t.Skip("no fusermount")
	}
	remote := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hello.txt"), []byte("hi"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(remote, "private"), 0o700))
	dial := func() (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		if err != nil {
			return nil, err
		}
		go srv.Serve() //nolint:errcheck
		return client, nil
	}

	cases := []struct {
		localUser string
		uid       uint32
	}{{"", uint32(os.Getuid())}} //nolint:gosec // uid is non-negative
	if root {
		cases = append(cases, struct {
			localUser string
			uid       uint32
		}{"65534", 65534})
	}
	for _, tc := range cases {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runMount(ctx, dial, cipher.PubKey{}, dir, "test",
				mountOptions{remoteRoot: remote, attrTTL: time.Second, entryTTL: time.Second, localUser: tc.localUser})
		}()
		var st syscall.Stat_t
		require.Eventually(t, func() bool {
			return syscall.Stat(filepath.Join(dir, "hello.txt"), &st) == nil
		}, 10*time.Second, 50*time.Millisecond, "mount %q", tc.localUser)
		require.Equal(t, tc.uid, st.Uid, "uid with local user %q", tc.localUser)
		require.Equal(t, uint32(0o600), st.Mode&0o777)
		// A file manager refuses every new name when statfs reports NameLen 0.
		var sfs syscall.Statfs_t
		require.NoError(t, syscall.Statfs(dir, &sfs))
		require.Positive(t, sfs.Namelen, "statfs name length")
		require.Positive(t, sfs.Blocks, "statfs blocks from the remote statvfs")
		// The file manager asks access() before it lists a folder. The owner of
		// the 0700 folder may list it; anyone else is refused by the mode.
		err := syscall.Access(filepath.Join(dir, "private"), unix.R_OK|unix.X_OK)
		if tc.localUser == "" {
			require.NoError(t, err, "access by the mounting user")
		} else {
			require.ErrorIs(t, err, syscall.EACCES, "access by a user that does not own the files")
		}
		info, err := os.ReadFile("/proc/self/mountinfo")
		require.NoError(t, err)
		var line string
		for _, l := range strings.Split(string(info), "\n") {
			if strings.Contains(l, " "+dir+" ") {
				line = l
			}
		}
		require.NotEmpty(t, line, "mountinfo for %s", dir)
		shared := tc.localUser != ""
		require.Equal(t, shared, strings.Contains(line, "allow_other"), line)
		require.Equal(t, shared, strings.Contains(line, "default_permissions"), line)
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("mount did not end")
		}
	}
}

func TestFillAttrFromFileInfoLinkCount(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	for _, p := range []string{dir, file} {
		fi, err := os.Lstat(p)
		require.NoError(t, err)
		var a fuse.Attr
		fillAttrFromFileInfo(fi, &a)
		require.Equal(t, uint32(1), a.Nlink, p)
	}
}

// sftpPeerDial returns a dial to an in-process sftp server over handlers, or
// the host filesystem when handlers is nil. While muted is set, the peer's
// answers are dropped, as from a peer that stopped answering.
func sftpPeerDial(t *testing.T, handlers *sftp.Handlers, muted *atomic.Bool, dials *atomic.Int32) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		dials.Add(1)
		client, local := net.Pipe()
		peer, server := net.Pipe()
		t.Cleanup(func() { _ = client.Close(); _ = peer.Close() }) //nolint:errcheck
		if handlers != nil {
			go sftp.NewRequestServer(server, *handlers).Serve() //nolint:errcheck
		} else {
			srv, err := sftp.NewServer(server)
			if err != nil {
				return nil, err
			}
			go srv.Serve() //nolint:errcheck
		}
		go func() { _, _ = io.Copy(peer, local) }() //nolint:errcheck
		mutedNow := muted
		go func() {
			buf := make([]byte, 64<<10)
			for {
				n, err := peer.Read(buf)
				if err != nil {
					_ = local.Close() //nolint:errcheck
					return
				}
				if mutedNow != nil && mutedNow.Load() {
					continue
				}
				if _, err := local.Write(buf[:n]); err != nil {
					return
				}
			}
		}()
		return client, nil
	}
}

// TestSftpRootSilentPeerRedials checks that a request to a peer that stopped
// answering fails over to a new session instead of waiting forever.
func TestSftpRootSilentPeerRedials(t *testing.T) {
	saved := sftpAnswerTimeout
	sftpAnswerTimeout = 200 * time.Millisecond
	defer func() { sftpAnswerTimeout = saved }()

	remote := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hello.txt"), []byte("hi"), 0o600))
	var muted atomic.Bool
	var dials atomic.Int32
	silentFirst := sftpPeerDial(t, nil, &muted, &dials)
	answering := sftpPeerDial(t, nil, nil, &dials)
	r := &sftpRoot{remoteRoot: remote, dial: func() (io.ReadWriteCloser, error) {
		if dials.Load() == 0 {
			return silentFirst()
		}
		return answering()
	}}
	_, _, err := r.session()
	require.NoError(t, err)
	defer r.close()
	muted.Store(true)

	done := make(chan error, 1)
	go func() {
		_, err := r.lstat(filepath.Join(remote, "hello.txt"))
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("lstat waited forever on a silent peer")
	}
	require.Equal(t, int32(2), dials.Load(), "a second session was dialed")
}

// TestSftpRootSessionSilentPeer checks that a peer which never sends its
// version packet fails the session instead of holding it forever.
func TestSftpRootSessionSilentPeer(t *testing.T) {
	saved := sftpAnswerTimeout
	sftpAnswerTimeout = 200 * time.Millisecond
	defer func() { sftpAnswerTimeout = saved }()

	var muted atomic.Bool
	var dials atomic.Int32
	muted.Store(true)
	r := &sftpRoot{remoteRoot: "/", dial: sftpPeerDial(t, nil, &muted, &dials)}
	done := make(chan error, 1)
	go func() {
		_, _, err := r.session()
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("session waited forever on a silent peer")
	}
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

// TestRemoteRootFallback checks that a mount of "/" on a peer that may not
// list it starts at the peer's shared storage, as on Android, else at its
// working folder.
func TestRemoteRootFallback(t *testing.T) {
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
			var dials atomic.Int32
			r := &sftpRoot{remoteRoot: "/", dial: sftpPeerDial(t, &handlers, nil, &dials)}
			c, _, err := r.session()
			require.NoError(t, err)
			defer r.close()
			if tc.shared {
				require.NoError(t, c.MkdirAll(remoteRootAndroidShared))
			}
			require.NoError(t, c.MkdirAll(remoteRootAndroidFiles))
			r.remoteRootFallback()
			require.Equal(t, tc.want, r.remoteRoot)
		})
	}
}

// TestSftpHandleWriteSendsChunksAtOnce checks that one FUSE write sends all
// its sftp chunks before the first answer, so it costs one round trip and not
// one per 32 KiB packet. The peer's answers are held until it has them all.
func TestSftpHandleWriteSendsChunksAtOnce(t *testing.T) {
	remote := t.TempDir()
	var sent atomic.Int64
	var hold atomic.Bool
	dial := func() (io.ReadWriteCloser, error) {
		client, local := net.Pipe()
		peer, server := net.Pipe()
		t.Cleanup(func() { _ = client.Close(); _ = peer.Close() }) //nolint:errcheck
		srv, err := sftp.NewServer(server)
		if err != nil {
			return nil, err
		}
		go srv.Serve() //nolint:errcheck
		toPeer := make(chan []byte, 1024)
		go func() {
			defer close(toPeer)
			for {
				buf := make([]byte, 64<<10)
				n, err := local.Read(buf)
				if err != nil {
					return
				}
				sent.Add(int64(n))
				toPeer <- buf[:n]
			}
		}()
		go func() {
			for b := range toPeer {
				if _, err := peer.Write(b); err != nil {
					return
				}
			}
		}()
		go func() {
			buf := make([]byte, 64<<10)
			for {
				n, err := peer.Read(buf)
				if err != nil {
					_ = local.Close() //nolint:errcheck
					return
				}
				for hold.Load() {
					time.Sleep(time.Millisecond)
				}
				if _, err := local.Write(buf[:n]); err != nil {
					return
				}
			}
		}()
		return client, nil
	}
	r := &sftpRoot{remoteRoot: remote, dial: dial}
	_, _, err := r.session()
	require.NoError(t, err)
	defer r.close()

	file := filepath.Join(remote, "w.bin")
	h, err := r.openFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	require.NoError(t, err)
	data := make([]byte, mountMaxWrite)
	for i := range data {
		data[i] = byte(i * 7)
	}
	before := sent.Load()
	hold.Store(true)
	type written struct {
		n     uint32
		errno syscall.Errno
	}
	done := make(chan written, 1)
	go func() {
		n, errno := h.Write(context.Background(), data, 0)
		done <- written{n, errno}
	}()
	pipelined := assert.Eventually(t, func() bool { return sent.Load()-before >= int64(len(data)) }, 5*time.Second, 10*time.Millisecond,
		"the client waited for an answer before sending the next chunk")
	hold.Store(false)
	w := <-done
	require.True(t, pipelined)
	require.Equal(t, syscall.Errno(0), w.errno)
	require.Equal(t, uint32(mountMaxWrite), w.n)
	require.Equal(t, syscall.Errno(0), h.Fsync(context.Background(), 0), "fsync on a peer without fsync@openssh.com")
	require.Equal(t, syscall.Errno(0), h.Release(context.Background()))
	got, err := os.ReadFile(file) //nolint:gosec // test temp dir
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestMountTransportShown(t *testing.T) {
	conn := struct{ io.ReadWriteCloser }{}
	require.Empty(t, mountTransportShown(conn))
	cases := []struct {
		transport string
		routed    bool
		want      string
	}{
		{"dmsg", false, "dmsg"},
		{"skynet", false, "skynet direct"},
		{"skynet", true, "skynet route"},
	}
	for _, tc := range cases {
		ct := ptyfsdocuments.ConnTransport{Transport: tc.transport, Routed: tc.routed}
		require.Equal(t, tc.want, mountTransportShown(ct))
	}
	bridged := bridgeConnTransport{ptyfsdocuments.ConnTransport{Transport: "skynet"}}
	require.Equal(t, "skynet", mountTransportShown(bridged))
}

// mountFuseSkip skips a test that needs to mount FUSE as this user.
func mountFuseSkip(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse")
	}
	if _, err := exec.LookPath("fusermount"); err != nil && os.Geteuid() != 0 {
		t.Skip("no fusermount")
	}
}

// TestRunMountBusyUnmounts checks that ending a mount that a process still
// has open takes it off the mount table, so the dir can be mounted again.
// Before, the plain unmount failed as busy and left a mount that answered
// every request with EIO.
func TestRunMountBusyUnmounts(t *testing.T) {
	mountFuseSkip(t)
	remote := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hello.txt"), []byte("hi"), 0o600))
	dial := func() (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		if err != nil {
			return nil, err
		}
		go srv.Serve() //nolint:errcheck
		return client, nil
	}
	dir := t.TempDir()
	t.Cleanup(func() { _ = mountDetach(dir) }) //nolint:errcheck
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runMount(ctx, dial, cipher.PubKey{}, dir, "test",
			mountOptions{remoteRoot: remote, attrTTL: time.Second, entryTTL: time.Second})
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "hello.txt"))
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
	busy, err := os.Open(filepath.Join(dir, "hello.txt")) //nolint:gosec // a file in the test mount
	require.NoError(t, err)
	defer busy.Close() //nolint:errcheck
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("mount did not end")
	}
	require.False(t, mountInfoPtyfsListed(dir), "a busy mount is still listed at %s", dir)
	st, err := os.Stat(dir)
	require.NoError(t, err)
	require.True(t, st.IsDir())
}

// ptyfsRootEIO is a mount root that fails every stat, as a pty fs mount whose
// session is gone does.
type ptyfsRootEIO struct{ fs.Inode }

func (*ptyfsRootEIO) Getattr(context.Context, fs.FileHandle, *fuse.AttrOut) syscall.Errno {
	return syscall.EIO
}

// TestMountStaleClear checks that a pty fs mount that answers EIO is
// unmounted before the dir is mounted again, and one that answers is kept.
func TestMountStaleClear(t *testing.T) {
	mountFuseSkip(t)
	opts := &fs.Options{}
	opts.MountOptions.Name = "skywire-ptyfs"

	stale := t.TempDir()
	t.Cleanup(func() { _ = mountDetach(stale) }) //nolint:errcheck
	server, err := fs.Mount(stale, &ptyfsRootEIO{}, opts)
	require.NoError(t, err)
	defer server.Unmount() //nolint:errcheck
	require.True(t, mountInfoPtyfsListed(stale))
	_, err = os.Stat(stale)
	require.ErrorIs(t, err, syscall.EIO)
	require.NoError(t, mountStaleClear(stale))
	require.False(t, mountInfoPtyfsListed(stale))
	_, err = os.Stat(stale)
	require.NoError(t, err)

	live := t.TempDir()
	server, err = fs.Mount(live, &fs.Inode{}, opts)
	require.NoError(t, err)
	defer server.Unmount() //nolint:errcheck
	require.Error(t, mountStaleClear(live))
	require.True(t, mountInfoPtyfsListed(live))

	require.NoError(t, mountStaleClear(t.TempDir()))
}

func TestMountInfoPtyfsAt(t *testing.T) {
	info := "36 35 98:0 / / rw,relatime master:1 - ext4 /dev/root rw\n" +
		"80 36 0:50 / /home/u/ptysftp/honor\\04070 rw,nosuid,nodev,relatime shared:40 - fuse.skywire-ptyfs 02ab rw,user_id=0,group_id=0\n" +
		"81 36 0:51 / /home/u/other rw,relatime shared:41 - fuse.sshfs host: rw\n"
	assert.True(t, mountInfoPtyfsAt(info, "/home/u/ptysftp/honor 70"))
	assert.False(t, mountInfoPtyfsAt(info, "/home/u/other"))
	assert.False(t, mountInfoPtyfsAt(info, "/home/u/ptysftp"))
}

// TestMountRunFailRemovesCreatedDir checks that a mount that fails leaves no
// dir it created, and keeps a dir that was already there.
func TestMountRunFailRemovesCreatedDir(t *testing.T) {
	fail := func() (net.Conn, error) { return nil, errors.New("peer away") }
	dir := filepath.Join(t.TempDir(), "peer")
	require.Error(t, MountRun(context.Background(), visorconfig.PtyFsMount{Dir: dir}, fail))
	require.NoDirExists(t, dir)

	kept := t.TempDir()
	require.Error(t, MountRun(context.Background(), visorconfig.PtyFsMount{Dir: kept}, fail))
	require.DirExists(t, kept)
}

func TestMountClearFrom(t *testing.T) {
	var detached []string
	detach := func(d string) error { detached = append(detached, d); return nil }
	require.NoError(t, mountClearFrom("/x/other", func(string) bool { return false }, detach))
	require.Empty(t, detached, "a dir that is not a pty fs mount is left alone")
	require.NoError(t, mountClearFrom("/x/ptyfs", func(string) bool { return true }, detach))
	require.Equal(t, []string{"/x/ptyfs"}, detached)
	require.Error(t, mountClearFrom("/x/busy", func(string) bool { return true }, func(string) error { return syscall.EBUSY }))
}
