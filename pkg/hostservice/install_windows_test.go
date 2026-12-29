//go:build windows && !tinygo

// Package hostservice pkg/hostservice/install_windows_test.go c2-vis-service
package hostservice

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/skycoin/skywire/pkg/util/pathutil"
)

func TestForeignEntryCheck(t *testing.T) {
	const own, shared = `D:\Program Files\skywire`, `D:\Games`
	for _, name := range []string{"skywire.exe", "Apps", "wintun.dll", "users.db", "contacts", "mail", "dmsg-async"} {
		require.NoError(t, foreignEntryCheck(own, name), name)
		require.NoError(t, foreignEntryCheck(shared, name), name)
	}
	for _, name := range []string{".film.mp4.skywire-part", "film.mp4"} {
		require.NoError(t, foreignEntryCheck(own, name), name)
		require.Error(t, foreignEntryCheck(shared, name), name)
	}
	for _, name := range []string{"version.dll", "Setup.EXE"} {
		require.Error(t, foreignEntryCheck(own, name), name)
	}
}

// A closed folder with any name keeps its service when the user adds files later.
func TestFolderClosed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	require.NoError(t, os.Mkdir(dir, 0o750))
	closed, err := folderClosed(dir)
	require.NoError(t, err)
	require.False(t, closed)
	if err := pathutil.AccessSet(dir, accessUsers); err != nil {
		t.Skip("needs administrator rights:", err)
	}
	found, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	closed, err = folderClosed(dir)
	require.NoError(t, err)
	require.True(t, closed, found.String())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "film.mp4"), nil, 0o600))
	require.NoError(t, foreignCheck(dir))
}
