package dmsgserver_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/dmsg/dmsgserver"
)

// TestConfig_PublicAddressV6_FoldsToDeployments checks that PublicAddressV6 is copied into
// each deployment's AdvertisedAddressV6, as `dmsg-server start` relies on.
func TestConfig_PublicAddressV6_FoldsToDeployments(t *testing.T) {
	c := dmsgserver.Config{
		Discovery:       "https://disc.example.com",
		PublicAddress:   "203.0.113.5:8081",
		PublicAddressV6: "[2001:db8::1]:8081",
	}
	ds := c.NormalizedDeployments()
	require.Len(t, ds, 1)
	assert.Equal(t, "203.0.113.5:8081", ds[0].AdvertisedAddress)
	assert.Equal(t, "[2001:db8::1]:8081", ds[0].AdvertisedAddressV6)
}

// TestConfig_PublicAddressV6_PerDeploymentOverride checks that a per-deployment v6 address
// wins over PublicAddressV6, as with v4.
func TestConfig_PublicAddressV6_PerDeploymentOverride(t *testing.T) {
	rawJSON := `{
        "dmsg": {
            "discovery": "https://disc-local.example.com",
            "advertised_address": "10.0.0.5:8081",
            "advertised_address_v6": "[fd00::5]:8081"
        },
        "public_address": "203.0.113.5:8081",
        "public_address_v6": "[2001:db8::1]:8081"
    }`
	var c dmsgserver.Config
	require.NoError(t, json.Unmarshal([]byte(rawJSON), &c))
	ds := c.NormalizedDeployments()
	require.Len(t, ds, 1)
	// Per-deployment values win on BOTH families — confirms the v6 fold
	// follows the exact same precedence as v4.
	assert.Equal(t, "10.0.0.5:8081", ds[0].AdvertisedAddress)
	assert.Equal(t, "[fd00::5]:8081", ds[0].AdvertisedAddressV6)
}

// TestConfig_NoPublicAddressV6_BackwardCompat checks that a v4-only config leaves
// AdvertisedAddressV6 empty, so the entry omits AddressV6.
func TestConfig_NoPublicAddressV6_BackwardCompat(t *testing.T) {
	c := dmsgserver.Config{
		Discovery:     "https://disc.example.com",
		PublicAddress: "203.0.113.5:8081",
	}
	ds := c.NormalizedDeployments()
	require.Len(t, ds, 1)
	assert.Equal(t, "203.0.113.5:8081", ds[0].AdvertisedAddress)
	assert.Empty(t, ds[0].AdvertisedAddressV6, "v4-only config must leave v6 advertisement empty")
}

// TestConfig_OnlyV6_FoldsCorrectly checks that a v6-only config gives a usable Deployment.
// The server skips publishing the empty v4 address.
func TestConfig_OnlyV6_FoldsCorrectly(t *testing.T) {
	c := dmsgserver.Config{
		Discovery:       "https://disc.example.com",
		PublicAddressV6: "[2001:db8::1]:8081",
	}
	ds := c.NormalizedDeployments()
	require.Len(t, ds, 1)
	assert.Empty(t, ds[0].AdvertisedAddress)
	assert.Equal(t, "[2001:db8::1]:8081", ds[0].AdvertisedAddressV6)
}
