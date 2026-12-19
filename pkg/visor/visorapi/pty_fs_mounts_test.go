package visorapi

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestPtyFsMountsUpsertRemove(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	a := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/a"}
	b := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/b"}
	ms := PtyFsMountsUpsert(nil, a)
	ms = PtyFsMountsUpsert(ms, b)
	require.Equal(t, []visorconfig.PtyFsMount{a, b}, ms)

	a2 := a
	a2.ReadOnly = true
	ms = PtyFsMountsUpsert(ms, a2)
	require.Equal(t, []visorconfig.PtyFsMount{b, a2}, ms, "same dir replaces")

	ms, err := PtyFsMountsRemove(ms, "/mnt/b")
	require.NoError(t, err)
	require.Equal(t, []visorconfig.PtyFsMount{a2}, ms)
	_, err = PtyFsMountsRemove(ms, "/mnt/b")
	require.Error(t, err)
}

func TestPtyFsMountsReplace(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	a := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/a"}
	b := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/b"}
	c := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/c"}
	ms := []visorconfig.PtyFsMount{a, b, c}

	b2 := visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/b2", RemoteRoot: "/srv", ReadOnly: true}
	out, err := PtyFsMountsReplace(ms, "/mnt/b", b2)
	require.NoError(t, err)
	require.Equal(t, []visorconfig.PtyFsMount{a, b2, c}, out, "replaced in place")
	require.Equal(t, []visorconfig.PtyFsMount{a, b, c}, ms, "the input is untouched")

	b3 := b
	b3.ReadOnly = true
	out, err = PtyFsMountsReplace(ms, "/mnt/b", b3)
	require.NoError(t, err, "keeping the dir is not a collision")
	require.Equal(t, []visorconfig.PtyFsMount{a, b3, c}, out)

	_, err = PtyFsMountsReplace(ms, "/mnt/b", visorconfig.PtyFsMount{PK: pk, Dir: "/mnt/c"})
	require.ErrorIs(t, err, ErrPtyFsMountDirTaken)
	_, err = PtyFsMountsReplace(ms, "/mnt/zz", b2)
	require.Error(t, err)
}
