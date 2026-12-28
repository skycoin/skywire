// In-process guard against silent message loss in the federated receive path, with mock
// dmsg and one CXO node per visor. Zero drops is required. Run with -race and -count=N.
package treestore

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

// visorMock collects the publisher + per-peer subscribers for one
// participant in the federated burst test.
type visorMock struct {
	pk    cipher.PubKey
	sk    cipher.SecKey
	pub   *Publisher
	subs  map[cipher.PubKey]*Subscriber // peer-PK → subscriber to that peer's feed
	rcvMu sync.Mutex
	// rcv[peerPK] is the ordered list of message bodies this visor
	// observed from peerPK. Appended under rcvMu in OnUpdate.
	rcv map[cipher.PubKey][][]byte
}

// federatedBurstRig holds N participants that publish to their own feed and subscribe to
// all others. The caller drives the burst and checks the rcv tallies.
type federatedBurstRig struct {
	env     *dmsgtest.Env
	visors  []*visorMock
	timeout time.Duration
}

func newFederatedBurstRig(t *testing.T, n int) *federatedBurstRig {
	t.Helper()
	const timeout = 30 * time.Second

	env := dmsgtest.NewEnv(t, timeout)
	// 1 dmsg-server is enough for in-process testing; the routing
	// layer doesn't matter for our receive-cascade focus.
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	rig := &federatedBurstRig{
		env:     env,
		visors:  make([]*visorMock, n),
		timeout: timeout,
	}

	// Generate keys + clients first so we can wire each visor's
	// publisher to its own dmsg client.
	for i := range n {
		pk, sk := cipher.GenerateKeyPair()
		_, err := env.NewClientWithKeys(pk, sk, &dmsg.Config{MinSessions: 1})
		require.NoErrorf(t, err, "visor %d: NewClientWithKeys", i)
		rig.visors[i] = &visorMock{
			pk:   pk,
			sk:   sk,
			subs: make(map[cipher.PubKey]*Subscriber, n-1),
			rcv:  make(map[cipher.PubKey][][]byte, n-1),
		}
	}

	// Look up clients by PK so each publisher binds to its own client, not relying on order.
	clientByPK := make(map[cipher.PubKey]*dmsg.Client, n)
	for _, c := range env.AllClients() {
		clientByPK[c.LocalPK()] = c
	}

	// Build publishers (each owns its own CXO node).
	for i, vm := range rig.visors {
		client := clientByPK[vm.pk]
		require.NotNilf(t, client, "visor %d: dmsg client lookup", i)
		pub, err := NewWithDMSG(dmsgcxo.Network{Client: client}, vm.sk, PubConfig{
			InMemoryDB:  true,
			BatchWindow: 5 * time.Millisecond,
		})
		require.NoErrorf(t, err, "visor %d: NewWithDMSG", i)
		t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
		vm.pub = pub
	}

	// Add subscribers on the publisher's CXO node and Connect, as session.go does.
	for i, vm := range rig.visors {
		for j, peer := range rig.visors {
			if i == j {
				continue
			}
			sub, err := NewSubscriberOnNode(vm.pub.Node(), peer.pk, SubConfig{})
			require.NoErrorf(t, err, "visor %d → %d: NewSubscriberOnNode", i, j)
			t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck
			peerPK := peer.pk
			receiver := vm
			sub.OnUpdate(func(events []UpdateEvent) {
				receiver.rcvMu.Lock()
				defer receiver.rcvMu.Unlock()
				for _, ev := range events {
					if ev.Value == nil {
						continue
					}
					buf := make([]byte, len(ev.Value))
					copy(buf, ev.Value)
					receiver.rcv[peerPK] = append(receiver.rcv[peerPK], buf)
				}
			})
			vm.subs[peer.pk] = sub
		}
	}

	// Connect every (i → j) subscription. Done after all publishers
	// are alive so each dial finds the remote's CXO node listening.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for i, vm := range rig.visors {
		for _, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			// Retry the dial, because dmsg registration may still be settling, seen as dmsg error 202.
			// Connect is safe to retry, since a failed dial stores nothing.
			sub, peerPK := vm.subs[peer.pk], peer.pk
			require.Eventuallyf(t, func() bool {
				return sub.Connect(ctx, peerPK) == nil
			}, timeout, 200*time.Millisecond,
				"visor %d → %s: subscriber.Connect never succeeded", i, peerPK)
		}
	}

	return rig
}

// publish writes body at msgs/<seq>. A fixed seq, unlike production UUIDs, keeps the order
// deterministic.
func (vm *visorMock) publish(t *testing.T, seq int, body []byte) {
	t.Helper()
	require.NoErrorf(t,
		vm.pub.Put(fmt.Sprintf("msgs/%05d", seq), body),
		"publisher.Put seq=%d", seq)
}

// waitForRcv polls until every pair has want entries, or returns an error naming the short
// pairs at the deadline.
func (rig *federatedBurstRig) waitForRcv(t *testing.T, want int, deadline time.Duration) error {
	t.Helper()
	end := time.Now().Add(deadline)
	for {
		if time.Now().After(end) {
			return rig.tallyReport(want)
		}
		if rig.allReceived(want) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (rig *federatedBurstRig) allReceived(want int) bool {
	for _, vm := range rig.visors {
		vm.rcvMu.Lock()
		for _, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			if len(vm.rcv[peer.pk]) < want {
				vm.rcvMu.Unlock()
				return false
			}
		}
		vm.rcvMu.Unlock()
	}
	return true
}

func (rig *federatedBurstRig) tallyReport(want int) error {
	var report []string
	for i, vm := range rig.visors {
		vm.rcvMu.Lock()
		for j, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			got := len(vm.rcv[peer.pk])
			if got < want {
				report = append(report, fmt.Sprintf(
					"visor[%d] received from visor[%d] (pk=%s…): got %d / want %d",
					i, j, peer.pk.Hex()[:8], got, want))
			}
		}
		vm.rcvMu.Unlock()
	}
	if len(report) == 0 {
		return nil
	}
	out := "federated burst: silent drops detected:\n"
	for _, line := range report {
		out += "  " + line + "\n"
	}
	return fmt.Errorf("%s", out)
}

// TestFederatedThreeVisorBurstDelivers checks that each of 3 visors publishes 10 messages
// and every other one receives all of them.
func TestFederatedThreeVisorBurstDelivers(t *testing.T) {
	const (
		n        = 3
		perVisor = 10
		deadline = 15 * time.Second
	)
	rig := newFederatedBurstRig(t, n)

	// Let the subscribe side settle, or the first publish can race the subscriber's filler.
	time.Sleep(200 * time.Millisecond)

	for _, vm := range rig.visors {
		for seq := 1; seq <= perVisor; seq++ {
			body := []byte("msg-" + strconv.Itoa(seq) + "-from-" + vm.pk.Hex()[:8])
			vm.publish(t, seq, body)
		}
	}

	require.NoError(t, rig.waitForRcv(t, perVisor, deadline))
}

// TestFederatedTwoVisorBidirectional checks exact content with 2 visors, to catch
// corruption that a count only test misses.
func TestFederatedTwoVisorBidirectional(t *testing.T) {
	const (
		n        = 2
		perVisor = 5
		deadline = 10 * time.Second
	)
	rig := newFederatedBurstRig(t, n)
	time.Sleep(200 * time.Millisecond)

	want := make(map[cipher.PubKey][][]byte, n)
	for _, vm := range rig.visors {
		for seq := 1; seq <= perVisor; seq++ {
			body := []byte("msg-" + strconv.Itoa(seq) + "-from-" + vm.pk.Hex()[:8])
			vm.publish(t, seq, body)
			want[vm.pk] = append(want[vm.pk], body)
		}
	}

	require.NoError(t, rig.waitForRcv(t, perVisor, deadline))

	for i, vm := range rig.visors {
		vm.rcvMu.Lock()
		for j, peer := range rig.visors {
			if peer.pk == vm.pk {
				continue
			}
			got := vm.rcv[peer.pk]
			require.Lenf(t, got, perVisor,
				"visor[%d] from visor[%d]: receive count", i, j)
			// Compare as sets, since BatchWindow coalesces Puts and applySnapshot iterates in map
			// order. Only exactly once delivery per path and body is guaranteed.
			wantSet := make(map[string]struct{}, perVisor)
			for _, body := range want[peer.pk] {
				wantSet[string(body)] = struct{}{}
			}
			gotSet := make(map[string]struct{}, len(got))
			for _, body := range got {
				gotSet[string(body)] = struct{}{}
			}
			require.Equalf(t, wantSet, gotSet,
				"visor[%d] from visor[%d]: body set mismatch", i, j)
		}
		vm.rcvMu.Unlock()
	}
}
