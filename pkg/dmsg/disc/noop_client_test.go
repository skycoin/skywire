//go:build !tinygo

package disc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestNewHTTP_EmptyAddress_NoOp checks that an empty address gives empty server lists and
// failing entry lookups.
func TestNewHTTP_EmptyAddress_NoOp(t *testing.T) {
	c := NewHTTP("", nil, logging.MustGetLogger("disc-test"))
	_, ok := c.(noDiscoveryClient)
	require.True(t, ok, "empty address must yield the no-op client")

	srvs, err := c.AvailableServers(context.Background())
	require.NoError(t, err)
	assert.Empty(t, srvs)

	all, err := c.AllServers(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all)

	pk, _ := cipher.GenerateKeyPair()
	_, err = c.Entry(context.Background(), pk)
	assert.ErrorIs(t, err, ErrNoAvailableServers)

	assert.NoError(t, c.PostEntry(context.Background(), nil))
}
