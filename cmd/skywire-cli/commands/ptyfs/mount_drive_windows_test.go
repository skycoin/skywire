//go:build windows

package cliptyfs

import (
	"context"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestDriveLabelShown asks the Windows shell for the name of a mounted drive.
func TestDriveLabelShown(t *testing.T) {
	const at, label = "R:", "Skywire peer-1"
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/", RemoteRoot: filepath.ToSlash(t.TempDir()), Transport: "dmsg"}
	var paths []string
	require.NoError(t, webdavRun(ctx, m, dial, func(ctx context.Context, url string) error {
		var err error
		paths, err = driveLabelKeys(url)
		require.NoError(t, err)
		defer driveLabelSet(url, label)()
		if err := driveAttach(ctx, url, at, false); err != nil {
			t.Skipf("this system mounts no WebDAV drive: %v", err)
		}
		defer func() { require.NoError(t, driveDetach(at)) }()
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command",
			"(New-Object -ComObject Shell.Application).NameSpace(17).ParseName('"+at+`\').Name`).CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, strings.TrimSpace(string(out)), label)
		return nil
	}))
	for _, path := range paths {
		_, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		require.ErrorIs(t, err, registry.ErrNotExist)
	}
}
