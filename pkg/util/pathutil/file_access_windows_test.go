//go:build windows

// Package pathutil pkg/util/pathutil/file_access_windows_test.go c0-com-util
package pathutil

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func accessOf(t *testing.T, path string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	handle, err := windows.CreateFile(name, windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	require.NoError(t, err)
	defer windows.CloseHandle(handle) //nolint:errcheck
	found, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	return found.String()
}

func TestFileRestrict(t *testing.T) {
	dir := t.TempDir()
	path, socket := filepath.Join(dir, "config.json"), filepath.Join(dir, "s.sock")
	require.NoError(t, os.WriteFile(path, []byte("one"), 0o600))
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer listener.Close() //nolint:errcheck

	require.NoError(t, FileRestrict(path))
	require.NoError(t, FileRestrict(socket))
	for _, p := range []string{path, socket} {
		access := accessOf(t, p)
		require.Contains(t, access, "D:P")
		require.NotContains(t, access, ";;;BU)")
		require.NotContains(t, access, ";;;WD)")
	}
	conn, err := net.Dial("unix", socket)
	require.NoError(t, err, "the user of the process can connect")
	require.NoError(t, conn.Close())

	before := accessOf(t, path)
	require.NoError(t, FileReplace(path, []byte("two"), 0o600))
	require.Equal(t, before, accessOf(t, path), "a new config keeps the access list")
}
