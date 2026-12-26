package dmsgscp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func requireFolderHolds(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, len(files), "%v", entries)
	for name, content := range files {
		got, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec
		require.NoError(t, err)
		require.Equal(t, content, string(got))
	}
}

func TestPartialFileSparesTheOldOne(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0640)) //nolint:gosec

	f, err := partialFileCreate(target, 0600)
	require.NoError(t, err)
	_, err = f.WriteString("ne")
	require.NoError(t, err)
	got, err := os.ReadFile(target) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "old", string(got))
	f.Discard()
	requireFolderHolds(t, dir, map[string]string{"a": "old"})

	f, err = partialFileCreate(target, 0600)
	require.NoError(t, err)
	_, err = f.WriteString("new")
	require.NoError(t, err)
	require.NoError(t, f.Commit())
	f.Discard()
	requireFolderHolds(t, dir, map[string]string{"a": "new"})
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0640), info.Mode().Perm(), "an existing file keeps its mode")
	}

	f, err = partialFileCreate(filepath.Join(dir, "b"), 0600)
	require.NoError(t, err)
	f.Discard()
	requireFolderHolds(t, dir, map[string]string{"a": "new"})
}

func TestPartialFileFollowsLinksAndSparesDevices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no links or devices")
	}
	dir := t.TempDir()
	target, link := filepath.Join(dir, "a"), filepath.Join(dir, "link")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0600))
	require.NoError(t, os.Symlink("a", link))
	f, err := partialFileCreate(link, 0600)
	require.NoError(t, err)
	_, err = f.WriteString("new")
	require.NoError(t, err)
	require.NoError(t, f.Commit())
	requireFolderHolds(t, dir, map[string]string{"a": "new", "link": "new"})
	info, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink)

	null, err := partialFileCreate(os.DevNull, 0600)
	require.NoError(t, err)
	require.NoError(t, null.Commit())
	info, err = os.Stat(os.DevNull)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeDevice)

	if os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(target, 0400))
		_, err = partialFileCreate(target, 0600)
		require.ErrorIs(t, err, os.ErrPermission, "a read-only file is not replaced")
	}
}
