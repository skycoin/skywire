package visor

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// roundTripDelayAPI is a remote visor whose RPCs take delay to answer.
type roundTripDelayAPI struct {
	visorapi.API
	pk      cipher.PubKey
	delay   time.Duration
	mu      sync.Mutex
	uptimes int
}

func (a *roundTripDelayAPI) Uptime() (float64, error) {
	a.mu.Lock()
	a.uptimes++
	a.mu.Unlock()
	time.Sleep(a.delay)
	return 1, nil
}

func (a *roundTripDelayAPI) Summary() (*visorapi.Summary, error) {
	return &visorapi.Summary{Overview: &visorapi.Overview{PubKey: a.pk}, Online: true}, nil
}

// TestRoundTripPerVisorOnSharedServer: two visors reached through the same
// dmsg server, so the dmsg tracker gives both one shared value, still get
// their own round trips in the visor list.
func TestRoundTripPerVisorOnSharedServer(t *testing.T) {
	srv, _ := cipher.GenerateKeyPair()
	nearPK, _ := cipher.GenerateKeyPair()
	farPK, _ := cipher.GenerateKeyPair()
	near := &roundTripDelayAPI{pk: nearPK, delay: 10 * time.Millisecond}
	far := &roundTripDelayAPI{pk: farPK, delay: 150 * time.Millisecond}

	hv := &Hypervisor{
		mu: new(sync.RWMutex),
		remoteVisors: map[cipher.PubKey]Conn{
			nearPK: {SrvPK: srv, API: near},
			farPK:  {SrvPK: srv, API: far},
		},
		summaryCache: map[cipher.PubKey]cachedSummary{},
	}
	hv.pollAllForCache(context.Background())

	shared := dmsgtracker.DmsgClientSummary{ServerPK: srv, RoundTrip: 920 * time.Millisecond}
	summaries := []visorapi.Summary{
		{Overview: &visorapi.Overview{PubKey: nearPK}, Online: true, DmsgStats: &shared},
		{Overview: &visorapi.Overview{PubKey: farPK}, Online: true, DmsgStats: &shared},
	}
	hv.roundTripAttach(summaries, time.Now())

	nearRow, farRow := ui2.NodeOf(summaries[0]), ui2.NodeOf(summaries[1])
	require.NotEqual(t, nearRow.RoundTrip, farRow.RoundTrip)
	require.GreaterOrEqual(t, nearRow.PingMS, 10)
	require.Less(t, nearRow.PingMS, 150)
	require.GreaterOrEqual(t, farRow.PingMS, 150)
	require.False(t, nearRow.RoundTripMeasuring)

	// A second poll inside roundTripMinInterval sends no second ping.
	hv.pollAllForCache(context.Background())
	require.Equal(t, 1, near.uptimes)
	require.Equal(t, 1, far.uptimes)
}

// TestRoundTripMeasuringUntilSampled: an online visor with no sample, or only
// an old one, is shown as measuring instead of a blank or the shared value.
func TestRoundTripMeasuringUntilSampled(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	hv := &Hypervisor{}
	shared := dmsgtracker.DmsgClientSummary{RoundTrip: 920 * time.Millisecond}
	s := []visorapi.Summary{{Overview: &visorapi.Overview{PubKey: pk}, Online: true, DmsgStats: &shared}}

	hv.roundTripAttach(s, time.Now())
	row := ui2.NodeOf(s[0])
	require.Empty(t, row.RoundTrip)
	require.True(t, row.RoundTripMeasuring)

	hv.roundTrips.set(pk, visorapi.RoundTripSample{RoundTrip: 40 * time.Millisecond, MeasuredAt: time.Now().Add(-cacheFreshWindow)})
	hv.roundTripAttach(s, time.Now())
	require.Nil(t, s[0].HypervisorRoundTrip)

	s[0].Online = false
	require.False(t, ui2.NodeOf(s[0]).RoundTripMeasuring)
}
