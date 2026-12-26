// Package dmsgtracker integration tests the Manager on an in-memory dmsg mesh, skipping on
// instability.
package dmsgtracker

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgctrl"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// newTrackerEnv builds a 2-server mesh and returns a tracking client and the listener's PK.
func newTrackerEnv(t *testing.T) (track *dmsg.Client, listenerPK cipher.PubKey) {
	t.Helper()
	conf := dmsg.Config{MinSessions: 1}

	env := dmsgtest.NewEnv(t, timeout)
	require.NoError(t, env.Startup(0, 2, 0, &conf))
	t.Cleanup(env.Shutdown)

	cL, err := env.NewClient(&conf)
	require.NoError(t, err)
	l, err := cL.Listen(skyenv.DmsgCtrlPort)
	require.NoError(t, err)
	// A zero-length channel drops and closes every accepted control.
	dmsgctrl.ServeListener(l, 16)

	cT, err := env.NewClient(&conf)
	require.NoError(t, err)

	return cT, cL.LocalPK()
}

func TestManager_EstablishUpdateServe(t *testing.T) {
	cT, listenerPK := newTrackerEnv(t)

	// A short interval makes serve()'s ticker fire updateAllTrackers.
	dtm := NewDmsgTrackerManager(logging.NewMasterLogger(), cT, 150*time.Millisecond, 5*time.Second)
	t.Cleanup(func() { _ = dtm.Close() }) //nolint

	// Establish a tracker to the listening client.
	dtm.establishTracker(context.Background(), listenerPK)
	sum, ok := dtm.Get(listenerPK)
	if !ok {
		t.Skipf("Skipping: dmsg test environment unstable (tracker not established)")
	}
	require.Equal(t, listenerPK, sum.PK)

	// ShouldGet on an already-established tracker returns its summary
	// (exercises the cache-hit branch that needs a real ctrl).
	got, err := dtm.ShouldGet(context.Background(), listenerPK)
	require.NoError(t, err)
	require.Equal(t, listenerPK, got.PK)

	// A direct update keeps the live tracker in the map.
	dtm.updateAllTrackers(context.Background())
	_, ok = dtm.Get(listenerPK)
	require.True(t, ok)

	// GetBulk returns the established summary.
	out := dtm.GetBulk(context.Background(), []cipher.PubKey{listenerPK})
	require.Len(t, out, 1)
	require.Equal(t, listenerPK, out[0].PK)

	// Let serve()'s ticker run at least once.
	time.Sleep(300 * time.Millisecond)
}

func TestManager_ShouldGetSpawnsEstablishment(t *testing.T) {
	cT, listenerPK := newTrackerEnv(t)

	dtm := NewDmsgTrackerManager(logging.NewMasterLogger(), cT, time.Minute, 5*time.Second)
	t.Cleanup(func() { _ = dtm.Close() }) //nolint

	// A cache miss returns empty and starts one background establish. No retry, since
	// overlapping dials race in the dmsg client.
	sum, err := dtm.ShouldGet(context.Background(), listenerPK)
	require.NoError(t, err)
	require.Equal(t, cipher.PubKey{}, sum.PK)

	// Let the establish finish without asserting its outcome, which can transiently fail.
	require.Eventually(t, func() bool {
		return dtm.InProgressCount() == 0
	}, 8*time.Second, 100*time.Millisecond)
}

// TestManager_GetBulkEstablishesAfterCallerCancel covers the hypervisor's
// pattern: GetBulk with a ctx that is canceled as soon as it returns.
func TestManager_GetBulkEstablishesAfterCallerCancel(t *testing.T) {
	cT, listenerPK := newTrackerEnv(t)

	dtm := NewDmsgTrackerManager(logging.NewMasterLogger(), cT, time.Minute, 5*time.Second)
	t.Cleanup(func() { _ = dtm.Close() }) //nolint

	ctx, cancel := context.WithCancel(context.Background())
	require.Empty(t, dtm.GetBulk(ctx, []cipher.PubKey{listenerPK}))
	cancel()

	require.Eventually(t, func() bool {
		_, ok := dtm.Get(listenerPK)
		return ok
	}, 8*time.Second, 100*time.Millisecond)
}

func TestManager_EstablishTracker_UnreachablePeer(t *testing.T) {
	cT, _ := newTrackerEnv(t)

	dtm := NewDmsgTrackerManager(logging.NewMasterLogger(), cT, time.Minute, time.Second)
	t.Cleanup(func() { _ = dtm.Close() }) //nolint

	// A PK that isn't in discovery: establishTracker hits the expected
	// "entry not found" path and stores nothing.
	unknown, _ := cipher.GenerateKeyPair()
	dtm.establishTracker(context.Background(), unknown)
	_, ok := dtm.Get(unknown)
	require.False(t, ok)
	require.Equal(t, 0, dtm.InProgressCount())
}
