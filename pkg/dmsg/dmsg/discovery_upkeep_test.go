package dmsg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// failingPutDisc refuses writes while failing is set.
type failingPutDisc struct {
	selfEntryDisc
	failing bool
}

func (d *failingPutDisc) PutEntry(ctx context.Context, sk cipher.SecKey, e *disc.Entry) error {
	if d.failing {
		return errors.New("discovery is away")
	}
	return d.selfEntryDisc.PutEntry(ctx, sk, e)
}

func TestSecondDiscoveryIsRetried(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()
	first := &selfEntryDisc{selfEntry: disc.NewClientEntry(pk, 1, []cipher.PubKey{srvPK})}
	second := &failingPutDisc{selfEntryDisc: selfEntryDisc{selfEntry: disc.NewClientEntry(pk, 1, nil)}, failing: true}

	c := new(EntityCommon)
	c.init(pk, sk, first, logging.MustGetLogger("test"), time.Hour)
	c.addDiscovery(second, "", "", cipher.PubKey{})
	c.sessions[srvPK] = &SessionCommon{rPK: srvPK}
	done := make(chan struct{})

	require.Error(t, c.updateClientEntry(context.Background(), done, "visor"))
	second.failing = false
	require.NoError(t, c.updateClientEntry(context.Background(), done, "visor"))
	_, puts := second.writes()
	require.Equal(t, 1, puts, "the failed write must be made up for")
	_, puts = first.writes()
	require.Equal(t, 1, puts, "the first discovery already had it")

	// The CXO feed keeps only the first discovery's entry alive.
	c.SetCXOKeepaliveHealthyFunc(func() (bool, uint64) { return true, 0 })
	c.lastUpdate.Store(time.Now().Add(-2 * time.Hour).UnixNano())
	require.NoError(t, c.updateClientEntry(context.Background(), done, "visor"))
	_, puts = second.writes()
	require.Equal(t, 2, puts)
	_, puts = first.writes()
	require.Equal(t, 1, puts)
}

func TestDiscoveryClientsMayOutnumberEndpoints(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	c := new(EntityCommon)
	c.init(pk, sk, &selfEntryDisc{}, logging.MustGetLogger("test"), time.Hour)
	upgraded := &selfEntryDisc{}
	c.setDiscoveryClients([]disc.APIClient{upgraded, &selfEntryDisc{}})
	require.Same(t, upgraded, c.primaryDiscovery())
	require.Len(t, c.snapshotDiscoveries(), 1)
}

func TestDiscoveredPeerFollowsItsEntry(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	peerPK, _ := cipher.GenerateKeyPair()
	s := NewServer(pk, sk, disc.NewMock(0), &ServerConfig{MaxSessions: 10}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); s.wg.Wait() }()
	active := make(map[cipher.PubKey]discoveredPeer)
	// Port 0 cannot be dialed, so no link comes up by itself.
	entry := func(addr string) []*disc.Entry { return []*disc.Entry{disc.NewServerEntry(peerPK, 0, addr, 10)} }

	s.discoveredPeersRefresh(ctx, active, entry("127.0.0.1:0"))
	require.Equal(t, "127.0.0.1:0", active[peerPK].addr)
	s.discoveredPeersRefresh(ctx, active, entry("127.0.0.2:0"))
	require.Equal(t, "127.0.0.2:0", active[peerPK].addr)

	s.peerSessionsMx.Lock()
	s.peerSessions[peerPK] = &SessionCommon{}
	s.peerSessionsMx.Unlock()
	s.discoveredPeersRefresh(ctx, active, nil)
	require.Contains(t, active, peerPK, "a working link outlives a lost entry")

	s.peerSessionsMx.Lock()
	delete(s.peerSessions, peerPK)
	s.peerSessionsMx.Unlock()
	s.discoveredPeersRefresh(ctx, active, nil)
	require.Empty(t, active)
	require.False(t, s.isPeerPK(peerPK))
}

func TestPeerMissPauseStartsShort(t *testing.T) {
	c := new(EntityCommon)
	dst, _ := cipher.GenerateKeyPair()
	require.False(t, c.peerMissed(dst))
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 30, 30} {
		c.notePeerMiss(dst)
		require.True(t, c.peerMissed(dst))
		require.Equal(t, want*time.Second, c.peerMiss[dst].pause)
	}
	c.peerMiss[dst] = peerMissRecord{until: time.Now().Add(-time.Minute), pause: peerMissPauseMax}
	require.False(t, c.peerMissed(dst))
	c.notePeerMiss(dst)
	require.Equal(t, peerMissPauseMin, c.peerMiss[dst].pause, "old misses do not count")
	c.clearPeerMiss(dst)
	require.False(t, c.peerMissed(dst))
}
