package dmsg

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestRelaySlotCap checks the global slot cap, release and refusal when unconfigured. Each
// acquire uses a distinct peer (see relay_share_test.go).
func TestRelaySlotCap(t *testing.T) {
	peer := func() cipher.PubKey { pk, _ := cipher.GenerateKeyPair(); return pk }

	// Unconfigured cap: never relay.
	var client EntityCommon
	require.False(t, client.tryAcquireRelaySlot(peer()), "unset cap must not relay")

	c := EntityCommon{maxRelayedStreams: 3}

	// Fill to capacity, one slot per peer.
	require.True(t, c.tryAcquireRelaySlot(peer()))
	require.True(t, c.tryAcquireRelaySlot(peer()))
	last := peer()
	require.True(t, c.tryAcquireRelaySlot(last))
	require.False(t, c.tryAcquireRelaySlot(peer()), "at capacity, further acquires fail")

	// Releasing one slot admits exactly one more.
	c.releaseRelaySlot(last)
	require.True(t, c.tryAcquireRelaySlot(peer()), "a freed slot is reusable")
	require.False(t, c.tryAcquireRelaySlot(peer()), "back at capacity")

	// The live count never overshoots the cap under concurrency.
	c2 := EntityCommon{maxRelayedStreams: 8}
	var granted int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if c2.tryAcquireRelaySlot(peer()) {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	require.Equal(t, int64(8), granted, "exactly cap slots granted, no overshoot")
	require.Equal(t, int64(8), c2.relayedStreams.Load(), "live count equals granted slots")
}
