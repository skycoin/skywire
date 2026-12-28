//go:build linux && !android

package cliptyfs

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"
)

func renameTestRoot(t *testing.T) (*sftpRoot, string) {
	remote := t.TempDir()
	var dials atomic.Int32
	r := &sftpRoot{remoteRoot: remote, dial: sftpPeerDial(t, nil, nil, &dials)}
	t.Cleanup(r.close)
	return r, remote
}

// TestRenameMovesOpenHandle writes through a handle after its folder was renamed
// and the session was lost.
func TestRenameMovesOpenHandle(t *testing.T) {
	r, remote := renameTestRoot(t)
	require.NoError(t, os.Mkdir(filepath.Join(remote, "a"), 0o750))
	h, err := r.openFile(filepath.Join(remote, "a", "f"), os.O_CREATE|os.O_WRONLY)
	require.NoError(t, err)
	require.NoError(t, r.rename(filepath.Join(remote, "a"), filepath.Join(remote, "b")))
	r.lost(r.gen)
	_, errno := h.Write(context.Background(), []byte("late"), 0)
	require.Zero(t, errno)
	r.writesDrain(filepath.Join(remote, "b", "f"))
	got, err := os.ReadFile(filepath.Join(remote, "b", "f")) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "late", string(got))
	require.Zero(t, h.Release(context.Background()))
}

func TestRenameReplaces(t *testing.T) {
	r, remote := renameTestRoot(t)
	from, to := filepath.Join(remote, "from"), filepath.Join(remote, "to")
	require.NoError(t, os.WriteFile(from, []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(to, []byte("old"), 0o600))
	require.NoError(t, r.rename(from, to))
	got, err := os.ReadFile(to) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "new", string(got))
}

func TestRenameRefusesExchange(t *testing.T) {
	const exchange = 2
	n := &sftpNode{}
	require.Equal(t, syscall.EINVAL, n.Rename(context.Background(), "a", n, "b", exchange))
}

// TestChangeRunTwice loses the connection after the change was made.
func TestChangeRunTwice(t *testing.T) {
	r, remote := renameTestRoot(t)
	p := filepath.Join(remote, "f")
	require.NoError(t, os.WriteFile(p, nil, 0o600))
	lost := false
	remove := func(c *sftp.Client) error {
		err := c.Remove(p)
		if !lost {
			lost = true
			return sftp.ErrSSHFxConnectionLost
		}
		return err
	}
	require.NoError(t, r.doChange(remove, sftpGone))
	require.ErrorIs(t, r.doChange(remove, sftpGone), os.ErrNotExist)
}
