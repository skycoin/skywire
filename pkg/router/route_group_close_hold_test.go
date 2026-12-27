package router

import (
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/emu"
	"github.com/skycoin/skywire/pkg/routing"
)

func closeHoldRig(t *testing.T, delays ...time.Duration) *emuRig {
	var legs []emuLegSpec
	for i, delay := range delays {
		link := emu.LinkConfig{Delay: delay}
		legs = append(legs, emuLegSpec{Up: link, Down: link, LatencyMs: 2 * float64(delay.Milliseconds()),
			Direct: len(delays) == 1, Name: fmt.Sprintf("leg%d", i)})
	}
	return newEmuRig(t, emuOpts{Legs: legs, LegRehome: true, LegState: true})
}

// TestRouteGroupCloseKeepsData writes and closes at once. The peer must read all of it.
func TestRouteGroupCloseKeepsData(t *testing.T) {
	for _, c := range []struct {
		name   string
		delays []time.Duration
	}{
		{"one leg", []time.Duration{5 * time.Millisecond}},
		{"two equal legs", []time.Duration{5 * time.Millisecond, 5 * time.Millisecond}},
		{"two unequal legs", []time.Duration{2 * time.Millisecond, 40 * time.Millisecond}},
	} {
		for _, size := range []int{6, 256 << 10} {
			t.Run(fmt.Sprintf("%s, %d bytes", c.name, size), func(t *testing.T) {
				t.Parallel()
				for range 8 {
					r := closeHoldRig(t, c.delays...)
					got := make(chan int, 1)
					go func() {
						data, _ := io.ReadAll(r.ExitConn()) //nolint:errcheck // the length tells
						got <- len(data)
					}()
					_, err := r.ClientConn().Write(make([]byte, size))
					require.NoError(t, err)
					require.NoError(t, r.ClientConn().Close())
					require.Equal(t, size, <-got)
					r.Close()
				}
			})
		}
	}
}

// TestCloseHoldEndsWithoutLeg loses the close of one leg.
func TestCloseHoldEndsWithoutLeg(t *testing.T) {
	r := closeHoldRig(t, time.Millisecond, time.Millisecond)
	rg := r.B.rg
	start := time.Now()
	first := rg.closeHoldLegs()[0]
	require.True(t, rg.closeHoldStart(first, func() { _ = rg.handleClosePacket(routing.CloseRequested) })) //nolint:errcheck
	require.False(t, rg.isRemoteClosed())
	require.Eventually(t, rg.isRemoteClosed, 2*closeHoldMax, 10*time.Millisecond)
	require.GreaterOrEqual(t, time.Since(start), closeHoldMax)
}

// TestCloseHoldEndsOnLocalClose closes a group that waits, which must not wait longer.
func TestCloseHoldEndsOnLocalClose(t *testing.T) {
	r := closeHoldRig(t, time.Millisecond, time.Millisecond)
	rg := r.B.rg
	require.True(t, rg.closeHoldStart(rg.closeHoldLegs()[0], func() { _ = rg.handleClosePacket(routing.CloseRequested) })) //nolint:errcheck
	start := time.Now()
	require.NoError(t, rg.Close())
	require.True(t, rg.isClosed())
	require.Less(t, time.Since(start), closeHoldMax/2)
}

// TestRouterHoldsClose sends the closes through the router, which must keep the group
// until the second leg has brought its close.
func TestRouterHoldsClose(t *testing.T) {
	r := closeHoldRig(t, time.Millisecond, time.Millisecond)
	rg := r.B.rg
	rt := &router{logger: logging.MustGetLogger("close-hold"), rt: r.B.rt,
		rgsNs: map[routing.RouteDescriptor]*NoiseRouteGroup{rg.desc: {rg: rg, Conn: rg}}}
	ids := rg.closeHoldLegs()
	require.Len(t, ids, 2)

	require.NoError(t, rt.handleClosePacket(t.Context(), routing.MakeClosePacket(ids[0], routing.CloseRequested)))
	require.False(t, rg.isRemoteClosed())
	_, held := rt.noiseRouteGroup(rg.desc)
	require.True(t, held)

	require.NoError(t, rt.handleClosePacket(t.Context(), routing.MakeClosePacket(ids[1], routing.CloseRequested)))
	require.True(t, rg.isRemoteClosed())
	_, held = rt.noiseRouteGroup(rg.desc)
	require.False(t, held)
}
