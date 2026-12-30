//go:build !mobile

// Package visor pkg/visor/hypervisor_file_places_test.go c3-vis-core
package visor

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFilePlacesMounts(t *testing.T) {
	require.Equal(t, []string{"/media/me/USB DISK", "/mnt/data", "/run/media/me/stick"}, filePlacesMounts([]byte(
		`/dev/sda2 / ext4 rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/sdc1 /run/media/me/stick vfat rw 0 0
/dev/sdb1 /media/me/USB\040DISK exfat rw 0 0
/dev/sdd1 /mnt/data ext4 rw 0 0
/dev/sdd1 /mnt/data ext4 rw 0 0
none /mnt tmpfs rw 0 0
`)))
	require.Equal(t, []string{"/storage/1A2B-3C4D"}, filePlacesMounts([]byte(
		`tmpfs /mnt tmpfs rw 0 0
/dev/fuse /mnt/user/0/emulated fuse rw 0 0
tmpfs /storage tmpfs rw 0 0
/dev/fuse /storage/emulated fuse rw 0 0
/dev/block/dm-9 /storage/emulated/0/Android/data f2fs rw 0 0
tmpfs /storage/self tmpfs rw 0 0
/dev/fuse /storage/1A2B-3C4D fuse rw 0 0
`)), "a phone lists its USB drive and not the inner mounts of the shared storage")
	require.Empty(t, filePlacesMounts(nil))
}

func TestFilePlaceName(t *testing.T) {
	require.Equal(t, "C:", filePlaceName("/C:/"))
	require.Equal(t, "stick", filePlaceName("/run/media/me/stick"))
	require.True(t, filePlacesWindows("/C:/Windows/System32"))
	require.False(t, filePlacesWindows("/home/me"))
}

func TestFilePlacesFind(t *testing.T) {
	client := filesTestClient(t)
	places := filePlacesFind(client, 10*time.Second)
	require.NotEmpty(t, places)
	require.True(t, places[0].Start)
	if runtime.GOOS == "windows" {
		found := false
		for _, place := range places[1:] {
			found = found || place.Name == "C:"
		}
		require.True(t, found, "C: is listed in %v", places)
	}

	dir := filepath.ToSlash(t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))
	if runtime.GOOS == "windows" {
		dir = "/" + dir
	}
	require.Equal(t, []string{dir}, filePlacesFolders(client, []string{dir + "/gone", dir + "/file", dir}, 10*time.Second))
}
