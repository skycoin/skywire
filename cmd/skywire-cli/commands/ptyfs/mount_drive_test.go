//go:build windows || darwin

package cliptyfs

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestDriveMounted lets the system mount a drive and uses it as a program would.
func TestDriveMounted(t *testing.T) {
	peer := t.TempDir()
	at := "Q:"
	if runtime.GOOS != "windows" {
		at = t.TempDir()
	}
	root := at + string(filepath.Separator)
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)
	require.NoError(t, os.WriteFile(filepath.Join(peer, "big.bin"), big, 0o600))
	pk, _ := cipher.GenerateKeyPair()
	dial := func() (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		srv, err := sftp.NewServer(server)
		if err != nil {
			return nil, err
		}
		go srv.Serve() //nolint:errcheck
		return client, nil
	}
	webdavDebug = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/", RemoteRoot: filepath.ToSlash(peer), Transport: "dmsg"}
	err := webdavRun(ctx, m, dial, func(ctx context.Context, url string) error {
		if err := driveAttach(ctx, url, at, false); err != nil {
			t.Skipf("this system mounts no WebDAV drive: %v", err)
		}
		defer func() { require.NoError(t, driveDetach(at)) }()
		got, err := os.ReadFile(root + "big.bin") //nolint:gosec // a test folder
		require.NoError(t, err)
		require.True(t, bytes.Equal(big, got), "the file read from the drive differs")

		require.NoError(t, os.Mkdir(root+"dir", 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(root, "dir", "up.bin"), big, 0o600))
		got, err = os.ReadFile(filepath.Join(peer, "dir", "up.bin")) //nolint:gosec // a test folder
		require.NoError(t, err)
		require.True(t, bytes.Equal(big, got), "the file written to the drive differs")

		require.NoError(t, os.Rename(filepath.Join(root, "dir", "up.bin"), root+"moved.bin"))
		require.FileExists(t, filepath.Join(peer, "moved.bin"))
		entries, err := os.ReadDir(root)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(entries), 3)
		require.NoError(t, os.Remove(root+"moved.bin"))
		require.NoFileExists(t, filepath.Join(peer, "moved.bin"))
		return nil
	})
	require.NoError(t, err)
}
