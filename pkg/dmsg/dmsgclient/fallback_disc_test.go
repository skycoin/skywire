// Package dmsgclient pkg/dmsg/dmsgclient/fallback_disc_test.go c1-net-dmsg
//
// Tests that AllServers prefers live discovery, so a seeded edge is not pinned to its seeds,
// and that AvailableServers stays on the seed client because boot must never block on it.
package dmsgclient

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// stubDisc implements only the EntryReader surface the tests exercise; the
// embedded interface makes any un-stubbed call an explicit panic.
type stubDisc struct {
	disc.APIClient
	all       []*disc.Entry
	allErr    error
	available []*disc.Entry
	entry     *disc.Entry
	entryErr  error
	entryHits int
}

func (s *stubDisc) Entry(context.Context, cipher.PubKey) (*disc.Entry, error) {
	s.entryHits++
	return s.entry, s.entryErr
}

func (s *stubDisc) AllServers(context.Context) ([]*disc.Entry, error) { return s.all, s.allErr }
func (s *stubDisc) AvailableServers(context.Context) ([]*disc.Entry, error) {
	return s.available, nil
}

func serverEntries(n int) []*disc.Entry {
	out := make([]*disc.Entry, n)
	for i := range out {
		pk, _ := cipher.GenerateKeyPair()
		out[i] = &disc.Entry{Static: pk, Server: &disc.Server{Address: "127.0.0.1:1"}}
	}
	return out
}

func TestFallbackDisc_AllServersPrefersLiveDiscovery(t *testing.T) {
	seeds := serverEntries(2)
	live := serverEntries(9)
	f := NewRegisteringFallbackDiscClient(
		&stubDisc{all: seeds, available: seeds},
		&stubDisc{all: live},
		logging.MustGetLogger("test"),
	)

	got, err := f.AllServers(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 9, "AllServers must return the LIVE deployment set, not the 2 seeds")
}

func TestFallbackDisc_AllServersFallsBackToSeedsOnLiveFailure(t *testing.T) {
	seeds := serverEntries(2)
	f := NewRegisteringFallbackDiscClient(
		&stubDisc{all: seeds, available: seeds},
		&stubDisc{allErr: errors.New("discovery unreachable")},
		logging.MustGetLogger("test"),
	)

	got, err := f.AllServers(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2, "on live-discovery failure the seed set keeps the client functional")
}

func TestFallbackDisc_AllServersFallsBackToSeedsOnEmptyLive(t *testing.T) {
	seeds := serverEntries(2)
	f := NewRegisteringFallbackDiscClient(
		&stubDisc{all: seeds, available: seeds},
		&stubDisc{all: nil},
		logging.MustGetLogger("test"),
	)

	got, err := f.AllServers(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2)
}

func TestFallbackDisc_AvailableServersStaysDirect(t *testing.T) {
	seeds := serverEntries(2)
	live := serverEntries(9)
	f := NewRegisteringFallbackDiscClient(
		&stubDisc{all: seeds, available: seeds},
		&stubDisc{all: live, available: live},
		logging.MustGetLogger("test"),
	)

	got, err := f.AvailableServers(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2, "AvailableServers is the boot path — it must answer from the direct/seed client without touching the live discovery")
}

// A folded-in dmsg server registers both halves under one key. The seed knows only the server
// half, so a client lookup must reach live discovery and not stop at "not of client" (102).
func TestFallbackDisc_EntrySeededServerOnlyPrefersLiveDualEntry(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()
	seed := &disc.Entry{Static: pk, Server: &disc.Server{Address: "127.0.0.1:1"}}
	live := &disc.Entry{Static: pk, Server: &disc.Server{Address: "127.0.0.1:1"},
		Client: &disc.Client{DelegatedServers: []cipher.PubKey{srvPK}}}
	direct := &stubDisc{entry: seed}
	http := &stubDisc{entry: live}
	f := NewRegisteringFallbackDiscClient(direct, http, logging.MustGetLogger("test"))

	got, err := f.Entry(context.Background(), pk)
	require.NoError(t, err)
	require.NotNil(t, got.Client, "the live dual entry, not the server-only seed")
	require.NotNil(t, got.Server)
	require.Equal(t, 1, http.entryHits)
}

func TestFallbackDisc_EntrySeededServerOnlyKeepsSeedWhenLiveFails(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	seed := &disc.Entry{Static: pk, Server: &disc.Server{Address: "127.0.0.1:1"}}
	f := NewRegisteringFallbackDiscClient(
		&stubDisc{entry: seed},
		&stubDisc{entryErr: errors.New("discovery unreachable")},
		logging.MustGetLogger("test"),
	)

	got, err := f.Entry(context.Background(), pk)
	require.NoError(t, err)
	require.Same(t, seed, got, "server bootstrap must keep working without the discovery")
}

func TestFallbackDisc_EntrySeededClientShortCircuits(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()
	seed := &disc.Entry{Static: pk, Client: &disc.Client{DelegatedServers: []cipher.PubKey{srvPK}}}
	http := &stubDisc{entry: seed}
	f := NewRegisteringFallbackDiscClient(&stubDisc{entry: seed}, http, logging.MustGetLogger("test"))

	got, err := f.Entry(context.Background(), pk)
	require.NoError(t, err)
	require.Same(t, seed, got)
	require.Equal(t, 0, http.entryHits, "a seeded client entry never consults the discovery")
}
