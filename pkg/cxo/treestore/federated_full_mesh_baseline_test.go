// Full mesh CXO tests with four members publishing and subscribing to all others, checking
// that CXO converges without the federated layer.

package treestore

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestFullMeshFourVisor_AllPairsDeliverByContent checks every body arrives exactly once on
// all 12 directed pairs. It does not check order, which applySnapshot does not keep.
func TestFullMeshFourVisor_AllPairsDeliverByContent(t *testing.T) {
	const (
		n        = 4
		perVisor = 8
		deadline = 20 * time.Second
	)
	rig := newFederatedBurstRig(t, n)

	// Settle first, because the Subscribed sentinel arrives after Connect returns.
	time.Sleep(200 * time.Millisecond)

	// Each visor publishes a deterministic body set so we can
	// assert content set-equality, not just counts.
	want := make(map[cipher.PubKey][][]byte, n)
	for _, vm := range rig.visors {
		for seq := 1; seq <= perVisor; seq++ {
			body := []byte("msg-" + strconv.Itoa(seq) + "-from-" + vm.pk.Hex()[:8])
			vm.publish(t, seq, body)
			want[vm.pk] = append(want[vm.pk], body)
		}
	}

	require.NoError(t, rig.waitForRcv(t, perVisor, deadline))

	// Set equality per directed pair, and the failure message names the pair.
	for i, vm := range rig.visors {
		vm.rcvMu.Lock()
		for j, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			got := vm.rcv[peer.pk]
			require.Lenf(t, got, perVisor,
				"visor[%d] received from visor[%d]: count drift (got %d, want %d)",
				i, j, len(got), perVisor)

			wantSet := make(map[string]struct{}, perVisor)
			for _, body := range want[peer.pk] {
				wantSet[string(body)] = struct{}{}
			}
			gotSet := make(map[string]struct{}, len(got))
			for _, body := range got {
				gotSet[string(body)] = struct{}{}
			}
			require.Equalf(t, wantSet, gotSet,
				"visor[%d] received from visor[%d]: content set mismatch", i, j)
		}
		vm.rcvMu.Unlock()
	}
}

// TestFullMeshFourVisor_ConcurrentBurstConverges publishes from all members at once, to
// exercise publisher contention and batch coalescing that serialized tests miss.
func TestFullMeshFourVisor_ConcurrentBurstConverges(t *testing.T) {
	const (
		n        = 4
		perVisor = 8
		deadline = 25 * time.Second
	)
	rig := newFederatedBurstRig(t, n)
	time.Sleep(200 * time.Millisecond)

	want := make(map[cipher.PubKey][][]byte, n)
	// Pre-compute the bodies so the inner goroutines have nothing
	// to allocate while contending on the publisher.
	for _, vm := range rig.visors {
		for seq := 1; seq <= perVisor; seq++ {
			body := []byte("conc-" + strconv.Itoa(seq) + "-from-" + vm.pk.Hex()[:8])
			want[vm.pk] = append(want[vm.pk], body)
		}
	}

	var wg sync.WaitGroup
	wg.Add(n)
	for _, vm := range rig.visors {
		go func() {
			defer wg.Done()
			for seq := 1; seq <= perVisor; seq++ {
				vm.publish(t, seq, want[vm.pk][seq-1])
			}
		}()
	}
	wg.Wait()

	require.NoError(t, rig.waitForRcv(t, perVisor, deadline))

	for i, vm := range rig.visors {
		vm.rcvMu.Lock()
		for j, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			got := vm.rcv[peer.pk]
			require.Lenf(t, got, perVisor,
				"concurrent burst visor[%d] from visor[%d]: count drift (got %d, want %d)",
				i, j, len(got), perVisor)

			wantSet := make(map[string]struct{}, perVisor)
			for _, body := range want[peer.pk] {
				wantSet[string(body)] = struct{}{}
			}
			gotSet := make(map[string]struct{}, len(got))
			for _, body := range got {
				gotSet[string(body)] = struct{}{}
			}
			require.Equalf(t, wantSet, gotSet,
				"concurrent burst visor[%d] from visor[%d]: content set mismatch under contention", i, j)
		}
		vm.rcvMu.Unlock()
	}
}

// TestFullMeshFourVisor_NoCrossContamination checks that rcv[peerPK] holds only what peerPK
// published, a negative check that the content tests would pass despite wrong routing.
func TestFullMeshFourVisor_NoCrossContamination(t *testing.T) {
	const (
		n        = 4
		perVisor = 4
		deadline = 15 * time.Second
	)
	rig := newFederatedBurstRig(t, n)
	time.Sleep(200 * time.Millisecond)

	// Bodies carry the sender's PK, so "from-<senderPK>" may only appear in rcv[senderPK].
	for _, vm := range rig.visors {
		for seq := 1; seq <= perVisor; seq++ {
			body := []byte("isol-" + strconv.Itoa(seq) + "-from-" + vm.pk.Hex()[:8])
			vm.publish(t, seq, body)
		}
	}
	require.NoError(t, rig.waitForRcv(t, perVisor, deadline))

	for i, vm := range rig.visors {
		vm.rcvMu.Lock()
		for j, peer := range rig.visors {
			if peer.pk == vm.pk {
				// Own PK must have no rcv entry, since the rig does not subscribe to itself.
				require.Empty(t, vm.rcv[vm.pk],
					"visor[%d] self-receive should be empty (full-mesh excludes self)", i)
				continue
			}
			wantPrefix := "isol-"
			wantFromTag := "-from-" + peer.pk.Hex()[:8]
			for _, body := range vm.rcv[peer.pk] {
				s := string(body)
				require.Containsf(t, s, wantPrefix,
					"visor[%d] from visor[%d]: body not isolation-tagged: %q", i, j, s)
				require.Containsf(t, s, wantFromTag,
					"visor[%d] from visor[%d]: cross-contamination — body %q lacks expected sender tag", i, j, s)
			}
		}
		vm.rcvMu.Unlock()
	}
}
