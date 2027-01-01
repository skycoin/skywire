//go:build linux && !android

package cliptyfs

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestMountRemoveFolder removes folders through a real mount, as a shell and a
// file manager do.
func TestMountRemoveFolder(t *testing.T) {
	mountFuseSkip(t)
	remote := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(remote, "full", "deep"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(remote, "full", "deep", ".hidden"), []byte("x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(remote, "empty"), 0o750))
	var dials atomic.Int32
	dial := sftpPeerDial(t, nil, nil, &dials)
	dir := t.TempDir()
	t.Cleanup(func() { _ = mountDetach(dir) }) //nolint:errcheck
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runMount(ctx, func() (io.ReadWriteCloser, error) { return dial() }, cipher.PubKey{}, dir, "test",
			mountOptions{remoteRoot: remote, attrTTL: time.Second, entryTTL: time.Second})
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "full"))
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)

	require.ErrorIs(t, syscall.Rmdir(filepath.Join(dir, "full")), syscall.ENOTEMPTY)
	require.ErrorIs(t, syscall.Rmdir(filepath.Join(dir, "missing")), syscall.ENOENT)
	require.NoError(t, syscall.Rmdir(filepath.Join(dir, "empty")))
	require.NoDirExists(t, filepath.Join(remote, "empty"))
	out, err := exec.Command("rm", "-r", filepath.Join(dir, "full")).CombinedOutput() //nolint:gosec // a folder of the test
	require.NoError(t, err, string(out))
	require.NoDirExists(t, filepath.Join(remote, "full"))
}
