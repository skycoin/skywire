// Package store tests the per-family merge (#1525). A dual-stack visor binds once per
// family, and Resolve must then return both addresses.
package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

func TestMemoryStore_BindMergesFamilyAddrs(t *testing.T) {
	ctx := context.Background()
	s := newMemoryStore()
	pk, _ := cipher.GenerateKeyPair()

	// Bind 1: IPv4 only (simulates visor's v4 HTTP bind).
	require.NoError(t, s.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
		RemoteAddr: "203.0.113.5",
	}))
	got, err := s.Resolve(ctx, types.STCPR, pk)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.5", got.RemoteAddr)
	require.Empty(t, got.RemoteAddrV6)

	// Bind 2: IPv6 only (simulates visor's v6 HTTP bind). Merge
	// must preserve the prior v4 addr.
	require.NoError(t, s.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
		RemoteAddrV6: "2001:db8::1",
	}))
	got, err = s.Resolve(ctx, types.STCPR, pk)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.5", got.RemoteAddr, "v4 addr must survive subsequent v6-only bind")
	require.Equal(t, "2001:db8::1", got.RemoteAddrV6)

	// Bind 3: refresh v4 with a NEW address. Merge must replace
	// the v4 addr but keep the v6 from the prior bind.
	require.NoError(t, s.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
		RemoteAddr: "203.0.113.99",
	}))
	got, err = s.Resolve(ctx, types.STCPR, pk)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.99", got.RemoteAddr, "fresh v4 bind replaces prior v4")
	require.Equal(t, "2001:db8::1", got.RemoteAddrV6, "v6 addr must survive v4-only re-bind")
}

func TestMemoryStore_BindV4OnlyBackwardCompat(t *testing.T) {
	// Callers that set only RemoteAddr must round-trip unchanged, with no v6 value added.
	ctx := context.Background()
	s := newMemoryStore()
	pk, _ := cipher.GenerateKeyPair()

	require.NoError(t, s.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
		RemoteAddr: "203.0.113.5",
	}))
	require.NoError(t, s.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
		RemoteAddr: "203.0.113.5", // 90s refresh, same addr
	}))
	got, err := s.Resolve(ctx, types.STCPR, pk)
	require.NoError(t, err)
	require.Equal(t, "203.0.113.5", got.RemoteAddr)
	require.Empty(t, got.RemoteAddrV6)
}
