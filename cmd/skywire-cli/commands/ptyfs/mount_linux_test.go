//go:build linux

package cliptyfs

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/cipher"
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
