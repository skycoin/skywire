// Package clirpc cmd/skywire-cli/commands/rpc/transport_counts_test.go c4-vis-cli
package clirpc

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransportCountsByPK(t *testing.T) {
	got, err := TransportCountsByPK(`{"a":{"stcpr":2,"total":2}}`)
	require.NoError(t, err)
	require.Equal(t, 2, got["a"]["total"])
	_, err = TransportCountsByPK("")
	require.Error(t, err)
}
