package cliptyfs

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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

func TestMountsEdit(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	dirA, err := filepath.Abs("/mnt/a")
	require.NoError(t, err)
	dirB, err := filepath.Abs("/mnt/b")
	require.NoError(t, err)
	a := visorconfig.PtyFsMount{PK: pk, Dir: dirA, RemoteRoot: "/srv"}
	b := visorconfig.PtyFsMount{PK: pk, Dir: dirB}
	ms := []visorconfig.PtyFsMount{a, b}

	cmd := &cobra.Command{Use: "mounts"}
	cmd.Flags().String("remote-root", "", "")
	cmd.Flags().String("local", "", "")
	cmd.Flags().String("owner", "", "")
	cmd.Flags().Bool("ro", false, "")
	mountsEditRemoteRoot, mountsEditLocal, mountsEditOwner, mountsEditReadOnly = "/", "", "bob", true
	require.NoError(t, cmd.Flags().Set("remote-root", "/"))
	require.NoError(t, cmd.Flags().Set("owner", "bob"))
	require.NoError(t, cmd.Flags().Set("ro", "true"))
	out, err := mountsEdit(cmd, ms, dirA)
	require.NoError(t, err)
	require.Equal(t, []visorconfig.PtyFsMount{{PK: pk, Dir: dirA, LocalUser: "bob", ReadOnly: true}, b}, out)

	_, err = mountsEdit(cmd, ms, filepath.Join(dirA, "zz"))
	require.Error(t, err)

	cmd = &cobra.Command{Use: "mounts"}
	cmd.Flags().String("local", "", "")
	require.NoError(t, cmd.Flags().Set("local", dirB))
	mountsEditLocal = dirB
	_, err = mountsEdit(cmd, ms, dirA)
	require.Error(t, err, "the dir of another saved mount is refused")
}
