package store

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
)

func TestKeepOtherFamilyDropsWithdrawnIPv6(t *testing.T) {
	stored := addrresolver.VisorData{
		RemoteAddr:     "203.0.113.5",
		RemoteAddrV6:   "2600::1",
		LocalAddresses: addrresolver.LocalAddresses{PublicIPv6: "2600::1"},
	}
	bind := addrresolver.VisorData{RemoteAddr: "203.0.113.6"}
	keepOtherFamily(&bind, stored)
	require.Empty(t, bind.RemoteAddrV6, "the visor moved to a network without IPv6")

	stored.PublicIPv6 = ""
	keepOtherFamily(&bind, stored)
	require.Equal(t, "2600::1", bind.RemoteAddrV6, "an observed address is kept")
}
