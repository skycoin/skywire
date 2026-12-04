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
