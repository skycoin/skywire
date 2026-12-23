// Package visor pkg/visor/pressure_test.go c3-vis-core
package visor

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestNextBusy(t *testing.T) {
	const mib = 1 << 20
	piZero := int64(448 * mib)
	host := int64(8192 * mib)
	for _, tc := range []struct {
		name         string
		busy         bool
		avail, total int64
		gc           float64
		want         bool
	}{
		{"pi zero with room", false, 120 * mib, piZero, 0.05, false},
		{"pi zero short of memory", false, 40 * mib, piZero, 0.05, true},
		{"pi zero stays busy until 20%", true, 80 * mib, piZero, 0.05, true},
		{"pi zero recovers", true, 100 * mib, piZero, 0.05, false},
		{"host with 1.3 GB free", false, 1300 * mib, host, 0.02, false},
		{"host with 200 MB free", false, 200 * mib, host, 0.02, true},
		{"host recovers past 512 MB", true, 600 * mib, host, 0.02, false},
		{"gc heavy", false, 0, 0, 0.30, true},
		{"gc settling", true, 0, 0, 0.15, true},
		{"gc recovered", true, 0, 0, 0.05, false},
		{"memory unknown", false, 0, 0, 0.05, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, nextBusy(tc.busy, tc.avail, tc.total, tc.gc))
		})
	}
}

func TestGCSamplerShare(t *testing.T) {
	s := newGCSampler()
	now := time.Now()
	share := s.share(now)
	require.GreaterOrEqual(t, share, 0.0)
	require.LessOrEqual(t, share, 1.0)
	for i := 1; i <= 10; i++ {
		s.share(now.Add(time.Duration(i) * pressureInterval))
	}
	// Only readings inside the window, plus the one that opens it, are kept.
	require.LessOrEqual(t, len(s.hist), int(pressureWindow/pressureInterval)+2)
}

func TestInboundGate(t *testing.T) {
	hvPK, _ := cipher.GenerateKeyPair()
	childPK, _ := cipher.GenerateKeyPair()
	otherPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		conf:       &visorconfig.V1{Hypervisors: []cipher.PubKey{hvPK}},
		hvInstance: &Hypervisor{mu: new(sync.RWMutex), remoteVisors: map[cipher.PubKey]Conn{childPK: {}}},
	}

	require.True(t, v.inboundGate(otherPK, tptypes.SUDPH, transport.LabelAutomatic), "not busy takes everything")

	v.pressure.busy.Store(true)
	require.False(t, v.inboundGate(otherPK, tptypes.SUDPH, transport.LabelAutomatic))
	require.True(t, v.inboundGate(otherPK, tptypes.SUDPH, transport.LabelUser))
	require.True(t, v.inboundGate(otherPK, tptypes.SUDPH, transport.LabelSkycoin))
	require.True(t, v.inboundGate(hvPK, tptypes.SUDPH, transport.LabelAutomatic), "own hypervisor")
	require.True(t, v.inboundGate(childPK, tptypes.SUDPH, transport.LabelAutomatic), "visor this one is the hypervisor of")
}

func TestReachDeclUnderPressure(t *testing.T) {
	v := &Visor{initLock: new(sync.RWMutex), tpM: &transport.Manager{}}
	v.pressure.busy.Store(true)
	d := v.reachDecl()
	require.Equal(t, []string{arfeed.AcceptsNone}, d.Accepts)
	require.Empty(t, d.Inbound)

	r := &arfeed.Reach{ReachDecl: d, Bound: []string{arfeed.TypeSUDPH, arfeed.TypeSTCPR}, Open: []string{arfeed.TypeSTCPR}, Live: true}
	for _, typ := range []string{arfeed.TypeSTCPR, arfeed.TypeSUDPH, arfeed.TypeQUIC, arfeed.TypeWT, arfeed.TypeWEBRTC} {
		require.Equal(t, arfeed.Unreachable, r.Verdict(typ, arfeed.NATFullCone, time.Now()), typ)
	}
}

// A visor that is not public and does not autoconnect refuses automatic
// webrtc only, so skynet dials to it still get sudph and stcpr.
func TestInboundGateOptedOutOfMesh(t *testing.T) {
	otherPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		initLock: new(sync.RWMutex),
		tpM:      &transport.Manager{},
		conf:     &visorconfig.V1{Transport: &visorconfig.Transport{}},
	}
	require.True(t, v.inboundGate(otherPK, tptypes.SUDPH, transport.LabelAutomatic))
	require.True(t, v.inboundGate(otherPK, tptypes.STCPR, transport.LabelAutomatic))
	require.False(t, v.inboundGate(otherPK, tptypes.WEBRTC, transport.LabelAutomatic))
	require.True(t, v.inboundGate(otherPK, tptypes.WEBRTC, transport.LabelUser))
	require.Equal(t, []string{arfeed.AcceptsNone}, v.reachDecl().Accepts)

	v.conf.Transport.PublicAutoconnect = true
	require.True(t, v.inboundGate(otherPK, tptypes.WEBRTC, transport.LabelAutomatic), "an autoconnecting visor takes them")

	v.conf.Transport.PublicAutoconnect = false
	v.conf.Public = true
	require.True(t, v.inboundGate(otherPK, tptypes.WEBRTC, transport.LabelAutomatic), "a public visor takes them")
}

// A visor that stays out of the address resolver and opens no direct
// transports takes none either, whatever their label.
func TestInboundGateHiddenAddress(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := &Visor{conf: &visorconfig.V1{Transport: &visorconfig.Transport{ARTransportLimit: -1}}}
	require.False(t, v.hidesAddress())
	require.True(t, v.inboundGate(pk, tptypes.STCPR, transport.LabelUser))

	v.conf.Transport.NoDirectTransports = true
	require.True(t, v.hidesAddress())
	require.False(t, v.inboundGate(pk, tptypes.STCPR, transport.LabelUser))
	require.False(t, v.inboundGate(pk, tptypes.WEBRTC, transport.LabelAutomatic))
	require.True(t, v.inboundGate(pk, tptypes.DMSG, transport.LabelUser))

	v.conf.Transport.ARTransportLimit = 0
	require.False(t, v.hidesAddress())
}
