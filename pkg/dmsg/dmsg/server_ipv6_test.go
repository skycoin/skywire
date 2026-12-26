// Tests for the server's optional IPv6 advertised address, with v4-only as the default.
package dmsg

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	dc := disc.NewMock(0)
	return NewServer(pk, sk, dc, nil, metrics.NewEmpty())
}

// TestServer_AdvertisedAddrV6_EmptyByDefault checks a new server has no v6 address and
// AdvertisedAddrV6 does not block.
func TestServer_AdvertisedAddrV6_EmptyByDefault(t *testing.T) {
	s := newTestServer(t)
	assert.Empty(t, s.AdvertisedAddrV6(),
		"Server with no SetAdvertisedAddrV6 call must report empty (v4-only contract)")
}

// TestServer_SetAdvertisedAddrV6_RoundTrip checks the getter returns the set value.
func TestServer_SetAdvertisedAddrV6_RoundTrip(t *testing.T) {
	s := newTestServer(t)
	s.SetAdvertisedAddrV6("[2001:db8::1]:8081")
	assert.Equal(t, "[2001:db8::1]:8081", s.AdvertisedAddrV6())
}

// TestServer_SetAdvertisedAddrV6_OverwriteAllowed checks that unlike v4 it can be set more
// than once, as the v6 address may be learned late.
func TestServer_SetAdvertisedAddrV6_OverwriteAllowed(t *testing.T) {
	s := newTestServer(t)
	s.SetAdvertisedAddrV6("[2001:db8::1]:8081")
	s.SetAdvertisedAddrV6("[2001:db8::2]:8081")
	assert.Equal(t, "[2001:db8::2]:8081", s.AdvertisedAddrV6())
}
