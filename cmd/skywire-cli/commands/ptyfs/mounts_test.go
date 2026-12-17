package cliptyfs

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestMountsArgsParse(t *testing.T) {
	op, dir, err := mountsArgsParse(nil)
	require.NoError(t, err)
	require.Equal(t, "ls", op)
	require.Empty(t, dir)

	op, dir, err = mountsArgsParse([]string{"rm", "mnt/peer"})
	require.NoError(t, err)
	require.Equal(t, "rm", op)
	require.True(t, filepath.IsAbs(dir))
	require.True(t, strings.HasSuffix(dir, filepath.FromSlash("/mnt/peer")))

	for _, bad := range [][]string{{"rm"}, {"ls", "x"}, {"add", "/x"}} {
		_, _, err = mountsArgsParse(bad)
		require.Error(t, err, bad)
	}
}

func TestMountsEntry(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	m, err := mountsEntry(pk.Hex(), "/mnt/peer/", "/", true, "auto")
	require.NoError(t, err)
	want, err := filepath.Abs("/mnt/peer")
	require.NoError(t, err)
	require.Equal(t, visorconfig.PtyFsMount{PK: pk, Dir: want, ReadOnly: true}, m)

	m, err = mountsEntry(pk.Hex(), "/mnt/peer", "/srv", false, "skynet")
	require.NoError(t, err)
	require.Equal(t, "/srv", m.RemoteRoot)
	require.Equal(t, "skynet", m.Transport)

	_, err = mountsEntry(pk.Hex()+"@1.2.3.4:2022", "/mnt/peer", "/", false, "auto")
	require.Error(t, err, "a tcp target cannot be saved")
}

// Every key is printed whole.
func TestMountsRender(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	out := mountsRender([]visorconfig.PtyFsMount{{PK: pk, Dir: "/mnt/a", ReadOnly: true}})
	require.Contains(t, out, pk.Hex())
	require.Contains(t, out, "/mnt/a")
	require.Regexp(t, `/mnt/a\s+`+pk.Hex()+`\s+/\s+ro\s+auto`, out)
	require.Contains(t, mountsRender(nil), "no saved mounts")
}

func TestMountsCmdRegistered(t *testing.T) {
	c, _, err := RootCmd.Find([]string{"mounts"})
	require.NoError(t, err)
	require.Same(t, mountsCmd, c)
	if runtime.GOOS != "linux" && runtime.GOOS != "js" {
		return
	}
	m, _, err := RootCmd.Find([]string{"mount"})
	require.NoError(t, err)
	require.NotNil(t, m.Flags().Lookup("persist"))
}

func TestMountsPersistLocalUserEveryForm(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	for _, target := range []string{pk.Hex(), "skynet://" + pk.Hex(), "dmsg://" + pk.Hex()} {
		eff, rest, err := mountTransportResolve(target, false)
		require.NoError(t, err, target)
		m, err := mountsEntry(rest, "/mnt/x", "/storage", false, eff)
		require.NoError(t, err, target)
		require.Equal(t, "wl", mountsLocalUserFill(m, "wl").LocalUser, target)
		m.LocalUser = "bob"
		require.Equal(t, "bob", mountsLocalUserFill(m, "wl").LocalUser, "explicit --local-user wins: %s", target)
	}
}
