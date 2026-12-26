// Tests for groupInbox.SubDropCount, the live signal that the StreamGroupMessages fan-out
// is silently dropping messages.
package visor

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
)

func TestGroupInbox_SubDropCount_DefaultsZero(t *testing.T) {
	// Fresh inbox with no subscribers + no deliveries → 0. Both the
	// live-sum and the accumulator paths must initialize empty.
	g := newGroupInbox(0)
	if got := g.SubDropCount(); got != 0 {
		t.Errorf("fresh inbox: SubDropCount = %d, want 0", got)
	}
}

func TestGroupInbox_SubDropCount_LiveSumWhenChannelFull(t *testing.T) {
	// Five messages into an undrained buf=1 channel overflow and count as drops.
	g := newGroupInbox(0)
	sub := g.subscribe(1)
	defer g.unsubscribe(sub)

	pk, _ := cipher.GenerateKeyPair()
	for range 5 {
		g.deliver("group-a", pk, skychatgroup.Message{Text: "x", TS: dropTestTS()})
	}
	// One message fits in the buf=1 channel, the other four drop.
	if got := g.SubDropCount(); got != 4 {
		t.Errorf("after 5 deliveries on buf=1 sub: SubDropCount = %d, want 4", got)
	}
}

func TestGroupInbox_SubDropCount_AccumulatesAcrossUnsubscribe(t *testing.T) {
	// Drops must survive unsubscribe, so the total stays monotonic across stream restarts.
	g := newGroupInbox(0)

	// Stream 1: 3 drops, then teardown.
	sub1 := g.subscribe(1)
	pk, _ := cipher.GenerateKeyPair()
	for range 4 {
		g.deliver("group-a", pk, skychatgroup.Message{Text: "x", TS: dropTestTS()})
	}
	if got := g.SubDropCount(); got != 3 {
		t.Fatalf("pre-unsubscribe: SubDropCount = %d, want 3", got)
	}
	g.unsubscribe(sub1)
	if got := g.SubDropCount(); got != 3 {
		t.Errorf("post-unsubscribe: SubDropCount = %d, want 3 (accumulator should carry forward)", got)
	}

	// Stream 2: subscribe afresh, no new drops yet → total unchanged.
	sub2 := g.subscribe(1)
	defer g.unsubscribe(sub2)
	if got := g.SubDropCount(); got != 3 {
		t.Errorf("fresh subscribe after teardown: SubDropCount = %d, want 3", got)
	}

	// Stream 2 drops 2 more.
	for range 3 {
		g.deliver("group-a", pk, skychatgroup.Message{Text: "y", TS: dropTestTS()})
	}
	if got := g.SubDropCount(); got != 5 {
		t.Errorf("post-second-stream drops: SubDropCount = %d, want 5 (3 accumulated + 2 live)", got)
	}
}

func TestGroupInbox_SubDropCount_AggregatesMultipleLiveSubs(t *testing.T) {
	// SubDropCount sums across concurrent subscribers.
	g := newGroupInbox(0)
	sub1 := g.subscribe(1)
	sub2 := g.subscribe(1)
	defer g.unsubscribe(sub1)
	defer g.unsubscribe(sub2)

	pk, _ := cipher.GenerateKeyPair()
	for range 4 {
		g.deliver("group-a", pk, skychatgroup.Message{Text: "x", TS: dropTestTS()})
	}
	// Each sub takes 1, drops 3 → total 6.
	if got := g.SubDropCount(); got != 6 {
		t.Errorf("2 live subs each buf=1, 4 deliveries: SubDropCount = %d, want 6", got)
	}
}

func TestGroupInbox_SubDropCount_RoomyChannelDoesNotDrop(t *testing.T) {
	// A buffer larger than the deliver count gives no drops. A draining goroutine instead
	// would race with the deliver loop on slow machines.
	g := newGroupInbox(0)
	const N = 50
	sub := g.subscribe(N * 2) // headroom; no select+default firings expected
	t.Cleanup(func() { g.unsubscribe(sub) })

	pk, _ := cipher.GenerateKeyPair()
	for range N {
		g.deliver("group-a", pk, skychatgroup.Message{Text: "x", TS: dropTestTS()})
	}
	if got := g.SubDropCount(); got != 0 {
		t.Errorf("buf=2N, N deliveries: SubDropCount = %d, want 0", got)
	}
}

var dropTestClock atomic.Int64

// dropTestTS gives each delivery its own TS, since the inbox does not fan
// a replay of a message it holds out again.
func dropTestTS() time.Time {
	return time.Unix(0, dropTestClock.Add(1))
}
