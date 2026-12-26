package router

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A leg's transport failing under a write must not fail the app's write while another leg
// is up.
func TestRouteGroupWriteSurvivesALegFailingUnderIt(t *testing.T) {
	rg, conns := createCapturingMuxRouteGroup(t)
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close() //nolint:errcheck,gosec
		}
	})
	require.NoError(t, rg.SetWriteDeadline(time.Now().Add(5*time.Second)))
	conns[0].workingTransport.Close() //nolint:errcheck,gosec

	rg.mu.Lock()
	tp, rule := rg.legs[0].tp, rg.legs[0].fwd
	rg.mu.Unlock()
	n, err := rg.write([]byte("payload"), tp, rule, rg.mux.legAt(0))
	require.NoError(t, err)
	require.Equal(t, len("payload"), n)
	require.Equal(t, []uint32{0}, conns[1].dataSeqs(), "the frame must go out on the surviving leg")

	n, err = rg.Write([]byte("more"))
	require.NoError(t, err)
	require.Equal(t, len("more"), n)
}

// With no other leg the failure is still the caller's to see.
func TestRouteGroupWriteFailsWhenNoOtherLegIsUp(t *testing.T) {
	rg, conns := createCapturingMuxRouteGroup(t)
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close() //nolint:errcheck,gosec
		}
	})
	require.NoError(t, rg.SetWriteDeadline(time.Now().Add(5*time.Second)))
	conns[0].workingTransport.Close() //nolint:errcheck,gosec
	conns[1].workingTransport.Close() //nolint:errcheck,gosec

	rg.mu.Lock()
	tp, rule := rg.legs[0].tp, rg.legs[0].fwd
	rg.mu.Unlock()
	_, err := rg.write([]byte("payload"), tp, rule, rg.mux.legAt(0))
	require.Error(t, err)
}

// The read loop can prune the dead leg between the pick and the failed write. The frame
// must still go out on the remaining leg.
func TestRouteGroupWriteSurvivesALegPrunedBeforeItsWriteFails(t *testing.T) {
	rg, conns := createCapturingMuxRouteGroup(t)
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close() //nolint:errcheck,gosec
		}
	})
	require.NoError(t, rg.SetWriteDeadline(time.Now().Add(5*time.Second)))
	conns[0].workingTransport.Close() //nolint:errcheck,gosec

	rg.mu.Lock()
	tp, rule := rg.legs[0].tp, rg.legs[0].fwd
	rg.legs = rg.legs[1:]
	rg.mu.Unlock()

	n, err := rg.write([]byte("payload"), tp, rule, rg.mux.legAt(0))
	require.NoError(t, err)
	require.Equal(t, len("payload"), n)
	require.Equal(t, []uint32{0}, conns[1].dataSeqs(), "the frame must go out on the remaining leg")
}
