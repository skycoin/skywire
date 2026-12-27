package transport

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDMSGFactoryNoNetwork covers the parts that need no dmsg client. Listen, Connect
// and acceptLoop need a live network.
func TestDMSGFactoryNoNetwork(t *testing.T) {
	f := NewDMSGFactory(nil, DefaultCXOPort)
	require.NotNil(t, f)

	// No listener yet → empty address.
	assert.Empty(t, f.Address())

	// Close with a nil listener must be safe and idempotent.
	f.Close()
	f.Close()
}
