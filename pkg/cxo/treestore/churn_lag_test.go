// Measures how fast a CXO subscriber converges to a fast changing publisher, over localhost
// TCP. It asserts only completeness and a generous ceiling, and logs the lag.
package treestore

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// churnSub tracks the subscriber's live path set and the time of the last event.
type churnSub struct {
	mu       sync.Mutex
	present  map[string]struct{}
	events   int // total UpdateEvent entries observed
	roots    int // total OnUpdate callbacks (≈ Roots filled)
	lastEvAt time.Time
}

func newChurnSub() *churnSub { return &churnSub{present: map[string]struct{}{}} }

func (c *churnSub) apply(events []UpdateEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roots++
	for _, ev := range events {
		c.events++
		if ev.Value == nil {
			delete(c.present, ev.Path)
		} else {
			c.present[ev.Path] = struct{}{}
		}
	}
	c.lastEvAt = time.Now()
}

func (c *churnSub) has(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.present[path]
	return ok
}

func (c *churnSub) snapshot() (int, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.present), c.events, c.roots
}

// diff returns the paths the subscriber is missing and those it should not hold, to tell
// tail lag from a dropped delete.
func (c *churnSub) diff(want map[string]struct{}) (missing, extra []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range want {
		if _, ok := c.present[p]; !ok {
			missing = append(missing, p)
		}
	}
	for p := range c.present {
		if _, ok := want[p]; !ok {
			extra = append(extra, p)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	return missing, extra
}

// waitConverge blocks until the subscriber's present set equals want (or
// timeout). It compares paths, since net-zero churn keeps a stale set's size.
func (c *churnSub) waitConverge(want map[string]struct{}, timeout time.Duration) (time.Duration, bool) {
	start := time.Now()
	end := start.Add(timeout)
	for {
		if missing, extra := c.diff(want); len(missing) == 0 && len(extra) == 0 {
			return time.Since(start), true
		}
		if time.Now().After(end) {
			return time.Since(start), false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// pathSet returns the paths fmt.Sprintf(format, i) for i in [from, to).
func pathSet(format string, from, to int) map[string]struct{} {
	s := make(map[string]struct{}, to-from)
	for i := from; i < to; i++ {
		s[fmt.Sprintf(format, i)] = struct{}{}
	}
	return s
}

func newChurnPair(t *testing.T, batchWindow time.Duration) (*Publisher, *churnSub) {
	t.Helper()
	_, skA := cipher.GenerateKeyPair()
	var pkA cipher.PubKey
	{
		// derive pkA from skA so subscriber can address the feed
		pk, err := skA.PubKey()
		require.NoError(t, err)
		pkA = pk
	}
	// With one Root kept, a subscriber that fills slower than the batch window
	// asks for swept objects and waits out the 59 s response timeout.
	pub, err := NewWithTCP("127.0.0.1:0", skA, PubConfig{
		InMemoryDB:  true,
		BatchWindow: batchWindow,
		KeepRoots:   200,
	})
	require.NoError(t, err, "NewWithTCP publisher")
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck

	addr := pub.Node().TCP().Address()
	require.NotEmpty(t, addr)

	cs := newChurnSub()
	sub, err := NewSubscriberTCP("", pkA, SubConfig{InMemoryDB: true})
	require.NoError(t, err, "NewSubscriberTCP")
	t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck
	sub.OnUpdate(cs.apply)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectTCP(ctx, addr), "ConnectTCP")

	// ConnectTCP can stay half attached and the watchdog skips feeds with no Root yet. Publish
	// a probe, reconnect until it arrives, then delete it to start empty and live.
	const probe = "__probe__/live"
	live := false
	for attempt := 0; attempt < 10 && !live; attempt++ {
		if attempt > 0 {
			_ = sub.ConnectTCP(ctx, addr) //nolint:errcheck // best-effort re-attach
		}
		require.NoError(t, pub.Put(probe, []byte("x")))
		require.NoError(t, pub.Flush())
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cs.has(probe) {
				live = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	require.True(t, live, "subscription never became live (no Root delivered after probe)")

	// Remove the probe and wait for the subscriber to drop it, so present
	// starts empty and the caller's target counts are exact.
	require.NoError(t, pub.Delete(probe))
	require.NoError(t, pub.Flush())
	require.Eventually(t, func() bool { return !cs.has(probe) }, 10*time.Second, 10*time.Millisecond,
		"probe deletion never propagated to the subscriber")
	return pub, cs
}

// TestCXOChurn_BurstFill publishes N entries at once, like 43 new transports, and measures
// how long the subscriber takes to hold all N.
func TestCXOChurn_BurstFill(t *testing.T) {
	for _, bw := range []time.Duration{5 * time.Millisecond, 100 * time.Millisecond} {
		t.Run(fmt.Sprintf("batch=%s", bw), func(t *testing.T) {
			pub, cs := newChurnPair(t, bw)
			const n = 43 // the observed live burst size

			pubStart := time.Now()
			for i := range n {
				require.NoError(t, pub.Put(fmt.Sprintf("tp/%05d", i), []byte(fmt.Sprintf("edge-%d", i))))
			}
			pubDur := time.Since(pubStart)

			lag, ok := cs.waitConverge(pathSet("tp/%05d", 0, n), 10*time.Second)
			present, events, roots := cs.snapshot()
			t.Logf("burst N=%d batch=%s: publish took %s; subscriber converged=%v in %s (present=%d events=%d roots=%d)",
				n, bw, pubDur.Round(time.Millisecond), ok, lag.Round(time.Millisecond), present, events, roots)
			require.True(t, ok, "subscriber must converge to all %d entries", n)
		})
	}
}

// TestCXOChurn_Sustained measures tail lag at realistic churn rates after a final Flush, to
// see whether the lost delete hazard is real or only from an unthrottled loop.
func TestCXOChurn_Sustained(t *testing.T) {
	// The Windows failure looked like the KeepRoots stall newChurnPair now
	// avoids. The skip stays until a Windows run shows that.
	if runtime.GOOS == "windows" {
		t.Skip("CXO root filling is unreliable on Windows CI runners")
	}
	for _, mutPerSec := range []int{20, 200, 2000} {
		t.Run(fmt.Sprintf("rate=%d/s", mutPerSec), func(t *testing.T) {
			pub, cs := newChurnPair(t, 20*time.Millisecond)

			const (
				churnDur   = 4 * time.Second
				liveTarget = 40
				// convergeBudget is the reported lag figure, and convergeGrace is extra time before a miss
				// counts as a dropped update rather than a slow runner.
				convergeBudget = 10 * time.Second
				convergeGrace  = 20 * time.Second
			)
			for i := range liveTarget {
				require.NoError(t, pub.Put(fmt.Sprintf("tp/%05d", i), []byte("seed")))
			}
			require.NoError(t, pub.Flush())
			_, seedOK := cs.waitConverge(pathSet("tp/%05d", 0, liveTarget), 5*time.Second)
			require.True(t, seedOK, "seed set must converge before churn")

			// One mutation = add newest + delete oldest (net-zero live size),
			// paced to mutPerSec.
			interval := time.Second / time.Duration(mutPerSec)
			next, oldest, ops := liveTarget, 0, 0
			churnEnd := time.Now().Add(churnDur)
			for time.Now().Before(churnEnd) {
				tick := time.Now()
				require.NoError(t, pub.Put(fmt.Sprintf("tp/%05d", next), []byte("live")))
				require.NoError(t, pub.Delete(fmt.Sprintf("tp/%05d", oldest)))
				next++
				oldest++
				ops += 2
				if d := interval - time.Since(tick); d > 0 {
					time.Sleep(d)
				}
			}
			// Force the final batch out — mirrors a visor's tp publisher settling
			// after the flap stops.
			require.NoError(t, pub.Flush())

			// Each iteration adds one path and deletes one, so [oldest, next) is what should be held.
			wantLive := pathSet("tp/%05d", oldest, next)

			tailLag, ok := cs.waitConverge(wantLive, convergeBudget)
			// Missing the budget may be a slow runner or a lost delete. Keep watching, so a slow run
			// does not fail the build and a dropped update is not reported as slow.
			var graceLag time.Duration
			graceOK := false
			if !ok {
				graceLag, graceOK = cs.waitConverge(wantLive, convergeGrace)
			}

			present, events, roots := cs.snapshot()
			t.Logf("churn rate=%d/s: %d ops in %s (%.0f/s achieved of %d/s asked); post-churn+flush converge=%v in %s; final present=%d (want %d) events=%d roots=%d",
				mutPerSec, ops, churnDur, float64(ops)/churnDur.Seconds(), 2*mutPerSec,
				ok, tailLag.Round(time.Millisecond), present, liveTarget, events, roots)

			if !ok && graceOK {
				// Slow, not inconsistent, so log it and do not fail, since this is not a timing gate.
				t.Logf("rate=%d/s: converged only after %s of extra grace (%.0f/s achieved); treating as a slow runner, not an inconsistency",
					mutPerSec, graceLag.Round(time.Millisecond), float64(ops)/churnDur.Seconds())
			}
			if !ok && !graceOK {
				missing, extra := cs.diff(wantLive)
				t.Fatalf("rate=%d/s: subscriber never reached the publisher's final live set, even after %s + %s of grace — this is a DROPPED UPDATE, not slowness.\n  present=%d want=%d events=%d roots=%d\n  missing (publisher has, subscriber lacks): %v\n  extra (subscriber has, publisher deleted): %v",
					mutPerSec, convergeBudget, convergeGrace, present, liveTarget, events, roots, missing, extra)
			}
			missing, extra := cs.diff(wantLive)
			require.Empty(t, missing, "lost entries after convergence (rate=%d/s)", mutPerSec)
			require.Empty(t, extra, "stale entries after convergence (rate=%d/s)", mutPerSec)
		})
	}
}
