// Tests how many routes a dial requests. A diversify dial needs a wide window, or it gets
// the same ranked candidates every time.
package router

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFindRouteNumFor_DiversifyDialAsksForAWindow(t *testing.T) {
	t.Cleanup(func() { SetDialDiversifyCandidates(dialDiversifyCandidatesDefault) })

	// A plain dial uses the finder default, but a diversify dial asks for the window.
	require.Equal(t, uint16(0), findRouteNum(0), "plain dial: the finder's own default")
	require.Equal(t, uint16(dialDiversifyCandidatesDefault), findRouteNumFor(0, &DialOptions{
		DiversifyTransports:     true,
		RequireDisjointFirstHop: true,
	}), "a non-mux pool fill still needs alternatives to choose from")

	// The pool's own shape: one leg, both diversify flags set.
	pool := &DialOptions{DiversifyTransports: true, RequireDisjointFirstHop: true}
	require.Equal(t, uint16(baseRouteCandidates), findRouteNum(1),
		"the plain dial is unchanged")
	require.Equal(t, uint16(dialDiversifyCandidatesDefault), findRouteNumFor(1, pool),
		"a pool fill asks for the whole window, not the rank-ordered top 3")

	// Live knob.
	require.True(t, SetDialDiversifyCandidates(40))
	require.Equal(t, uint16(40), findRouteNumFor(1, pool))

	// A mux degree that already asks for more keeps its own number.
	require.True(t, SetDialDiversifyCandidates(5))
	require.Equal(t, uint16(12), findRouteNumFor(10, pool),
		"mux 10 + headroom 2 beats a 5-route window")
}

// Only dials with both diversify flags get the window, so mux dials do no extra finder work.
func TestFindRouteNumFor_PlainDialsUnchanged(t *testing.T) {
	require.Equal(t, findRouteNum(1), findRouteNumFor(1, nil))
	require.Equal(t, uint16(0), findRouteNumFor(0, nil), "no opts: the sentinel survives")
	require.Equal(t, findRouteNum(1), findRouteNumFor(1, &DialOptions{}))
	require.Equal(t, findRouteNum(1), findRouteNumFor(1, &DialOptions{DiversifyTransports: true}),
		"diversify without RequireDisjointFirstHop is not a pool fill")
	require.Equal(t, findRouteNum(1), findRouteNumFor(1, &DialOptions{RequireDisjointFirstHop: true}))
}
