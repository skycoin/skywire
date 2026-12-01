// Package dmsg pkg/dmsg/dmsg/server_entry_unspecified_test.go
package dmsg

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A server with no public address falls back to its listener, which on a
// visor is bound to [::]. That address must not reach discovery.
func TestUpdateServerEntrySkipsUnspecifiedAddress(t *testing.T) {
	ctx := context.Background()
	for _, addr := range []string{"[::]:45841", "0.0.0.0:8081", ":8081"} {
		c, _, dc, pk := dualEntity(t, "unspecified")
		require.NoError(t, c.updateServerEntry(ctx, addr, "", 10, ""))
		_, err := dc.Entry(ctx, pk)
		require.Error(t, err, "no entry must be registered for %s", addr)
	}
}

// The client half of a visor stays registered without a server half.
func TestUpdateServerEntryUnspecifiedKeepsClientHalf(t *testing.T) {
	c, ep, dc, pk := dualEntity(t, "unspecified-client")
	ctx := context.Background()
	srv, _ := cipher.GenerateKeyPair()

	_, err := c.updateClientEntryOnEndpoint(ctx, ep, "visor", []cipher.PubKey{srv}, true)
	require.NoError(t, err)
	require.NoError(t, c.updateServerEntry(ctx, "[::]:45841", "", 10, ""))

	got, err := dc.Entry(ctx, pk)
	require.NoError(t, err)
	require.NotNil(t, got.Client)
	require.Nil(t, got.Server)
}
