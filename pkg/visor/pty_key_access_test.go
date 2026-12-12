package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestPtyKeyAccessCheck(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	folder := t.TempDir()
	require.NoError(t, ptyKeyAccessCheck([]visorconfig.PtyKeyAccess{{PK: pk, Root: folder}, {PK: pk}}))
	require.Error(t, ptyKeyAccessCheck([]visorconfig.PtyKeyAccess{{PK: pk, Root: "srv/share"}}))
	converted := ptyKeyAccessOf([]visorconfig.PtyKeyAccess{{PK: pk, Root: folder}})
	require.Len(t, converted, 1)
	require.Equal(t, pk, converted[0].PK)
	require.Equal(t, folder, converted[0].Root)
}
