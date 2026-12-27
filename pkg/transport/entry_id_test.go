// Package transport pkg/transport/entry_id_test.go c2-net-transport
package transport

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

func TestEntryIDValid(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	for _, typ := range append(types.Known(), types.LOCAL, types.WSLegacy) {
		e := MakeEntry(a, b, typ, LabelAutomatic)
		require.True(t, e.IDValid(), typ)
		e.Type = types.NormalizeType(typ)
		require.True(t, e.IDValid(), "%s under its new name", typ)
	}
	e := MakeEntry(a, b, types.STCPR, LabelAutomatic)
	e.Type = types.DMSG
	require.False(t, e.IDValid(), "another type")
	c, _ := cipher.GenerateKeyPair()
	e = MakeEntry(a, b, types.STCPR, LabelAutomatic)
	e.Edges = SortEdges(a, c)
	require.False(t, e.IDValid(), "other edges")
}
