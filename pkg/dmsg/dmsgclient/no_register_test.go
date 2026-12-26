// no_register_test.go tests that outbound-only CLI tools publish no dmsg discovery entry,
// because they accept no inbound dials.
package dmsgclient

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// Every helper builds its config through clientConfig. A dropped NoRegister field would fail
// silently, as the tool still works and only litters the discovery.
func TestClientConfigCarriesNoRegister(t *testing.T) {
	t.Cleanup(func() { NoRegister = false })

	NoRegister = true
	require.True(t, clientConfig(1).NoRegister,
		"an outbound-only tool must not publish an entry")

	NoRegister = false
	require.False(t, clientConfig(1).NoRegister,
		"a listening tool keeps its entry: that is what makes it dialable")

	require.Equal(t, 3, clientConfig(3).MinSessions, "session count still plumbs through")
}

// The client honors the helpers' config. Unpublished is what `visor state` reports and what
// the serve loop checks before its first post.
func TestNoRegisterSuppressesTheEntry(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()

	require.True(t, dmsg.NewClient(pk, sk, nil, &dmsg.Config{MinSessions: 1, NoRegister: true}).Unpublished())
	require.False(t, dmsg.NewClient(pk, sk, nil, &dmsg.Config{MinSessions: 1}).Unpublished())
}
