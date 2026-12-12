package pty

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// sftpRootClient serves one root-limited sftp session over a pipe and
// returns a client for it.
func sftpRootClient(t *testing.T, rootPath string) *sftp.Client {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveSftpRoot(ctx, logging.MustGetLogger("test"), serverConn, rootPath) }()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.Close() //nolint:errcheck
		cancel()
		if err := <-served; err != nil {
			t.Logf("sftp session ended: %v", err)
		}
	})
	return client
}

// TestSftpRootServesOnlyItsFolder: a key limited to a folder sees it as /,
// can read and write inside it, and cannot reach a file beside it by ".."
// or through a symlink.
func TestSftpRootServesOnlyItsFolder(t *testing.T) {
	base := t.TempDir()
	rootPath := filepath.Join(base, "shared")
	require.NoError(t, os.Mkdir(rootPath, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(base, "secret"), []byte("outside"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(rootPath, "inside.txt"), []byte("inside"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(base, "secret"), filepath.Join(rootPath, "escape")))

	client := sftpRootClient(t, rootPath)

	file, err := client.Open("/inside.txt")
	require.NoError(t, err)
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Equal(t, "inside", string(content))

	written, err := client.Create("/new/../made.txt")
	require.NoError(t, err)
	_, err = written.Write([]byte("made"))
	require.NoError(t, err)
	require.NoError(t, written.Close())
	made, err := os.ReadFile(filepath.Join(rootPath, "made.txt")) //nolint:gosec // a test temp dir
	require.NoError(t, err)
	require.Equal(t, "made", string(made))

	require.NoError(t, client.Mkdir("/dir"))
	require.NoError(t, client.Rename("/made.txt", "/dir/moved.txt"))
	infos, err := client.ReadDir("/")
	require.NoError(t, err)
	var names []string
	for _, info := range infos {
		names = append(names, info.Name())
	}
	sort.Strings(names)
	require.Equal(t, []string{"dir", "escape", "inside.txt"}, names)

	// ".." above the root stays at the root: /../secret is root/secret.
	_, err = client.Open("/../secret")
	require.Error(t, err)
	// A symlink out of the folder is refused.
	_, err = client.Open("/escape")
	require.Error(t, err)
	_, err = client.Stat("/escape")
	require.Error(t, err)
}

func TestKeyAccessSetAndFilesOnly(t *testing.T) {
	limited, _ := cipher.GenerateKeyPair()
	free, _ := cipher.GenerateKeyPair()
	h := NewHost(nil, nil)
	// An invalid entry is reported and refuses its key everything.
	require.Error(t, h.KeyAccessSet([]KeyAccess{{PK: limited, Root: "relative/dir"}}))
	require.ErrorIs(t, h.keyAccessShellRefusal(limited), errKeyAccessRefused)
	pipeServer, pipeClient := net.Pipe()
	defer pipeClient.Close() //nolint:errcheck
	require.ErrorIs(t, handleSftp(h)(withRemotePK(context.Background(), limited), nil, pipeServer), errKeyAccessRefused)

	require.NoError(t, h.KeyAccessSet([]KeyAccess{{PK: limited, Root: t.TempDir()}}))
	require.ErrorIs(t, h.keyAccessShellRefusal(limited), errKeyAccessFilesOnly)
	require.NoError(t, h.keyAccessShellRefusal(free))

	// A shell for a files-only key is refused before any pty starts.
	err := handlePty(h)(withRemotePK(context.Background(), limited), nil, nil)
	require.ErrorIs(t, err, errKeyAccessFilesOnly)

	serverConn, clientConn := net.Pipe()
	defer clientConn.Close() //nolint:errcheck
	err = handleExecStream(h)(withRemotePK(context.Background(), limited), nil, serverConn)
	require.ErrorIs(t, err, errKeyAccessFilesOnly)
}
