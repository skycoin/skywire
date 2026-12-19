package visor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/cxosub"
)

func TestARFastResolveServesAPeerOncePerWindow(t *testing.T) {
	var idx arBindingsIndex
	now := time.Now()
	require.True(t, idx.mayServe("pk/stcpr", now))
	require.False(t, idx.mayServe("pk/stcpr", now.Add(time.Second)), "a repeat, likely after a failed dial, goes to the resolver")
	require.True(t, idx.mayServe("pk/squicr", now), "another type is its own lookup")
	require.True(t, idx.mayServe("pk/stcpr", now.Add(fastResolveRepeatAfter)), "the window passes")
}

func TestARBindingsHoldReleasesWhenIdle(t *testing.T) {
	mgr := cxosub.NewManager(cxosub.Deps{}, 0)
	t.Cleanup(mgr.Close)
	refcount := func() int {
		for _, st := range mgr.Status() {
			if st.Feed == CXOFeedString(FeedARBindings) {
				return st.Refcount
			}
		}
		return 0
	}

	var idx arBindingsIndex
	first := idx.hold(mgr)
	require.Equal(t, first, idx.hold(mgr), "a lookup inside a hold keeps its start")
	require.Equal(t, 1, refcount(), "one hold however many lookups")

	idx.holdMu.Lock()
	idx.release.Stop()
	idx.lastUse = time.Now().Add(-arBindingsIdleRelease)
	idx.holdMu.Unlock()
	idx.releaseIfIdle(mgr)
	require.Equal(t, 0, refcount(), "released after the idle time")

	// Windows clocks can return the same instant, so only order is checked.
	require.False(t, idx.hold(mgr).Before(first), "the next lookup starts a new hold")
	require.Equal(t, 1, refcount())
}
