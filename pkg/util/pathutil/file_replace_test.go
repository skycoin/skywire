// Package pathutil pkg/util/pathutil/file_replace_test.go c0-com-util
package pathutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFileReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	require.NoError(t, FileReplace(path, []byte("one"), 0o600))
	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	require.NoError(t, os.Chmod(path, 0o640)) //nolint:gosec
	require.NoError(t, FileReplace(path, []byte("two"), 0o600))
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "two", string(got))
	if runtime.GOOS != "windows" {
		info, err = os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o640), info.Mode().Perm(), "an existing file keeps its mode")
	}
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, left, 1, "no temporary file stays behind")
}

func TestFileReplaceFollowsLink(t *testing.T) {
	dir := t.TempDir()
	path, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	require.NoError(t, os.WriteFile(path, []byte("one"), 0o600))
	if err := os.Symlink(path, link); err != nil {
		t.Skip("no symlinks here")
	}
	require.NoError(t, FileReplace(link, []byte("two"), 0o600))
	info, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink, "the link stays a link")
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "two", string(got))
}

func TestFileReplaceInClosedFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs folder rights that hold")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(path, []byte("one"), 0o600))
	require.NoError(t, os.Chmod(dir, 0o500))                       //nolint:gosec
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o700)) }) //nolint:gosec
	require.NoError(t, FileReplace(path, []byte("two"), 0o600))
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "two", string(got))
}
