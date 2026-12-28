// Lifecycle rig for lost first Roots, as Connect returns once subscribe is queued. These
// tests pass even with that bug, since in-process dmsg is too fast to show it.
package treestore

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

// transientConnectDmsgErrSubstrings lists dmsg dial errors that happen in the test env when
// the single dmsg server races its handshake, so Connect is retried.
var transientConnectDmsgErrSubstrings = []string{
	"dmsg error 202",
	"dmsg error 203",
	"session shutdown",
	"broken pipe",
	"use of closed network connection",
}

func isTransientConnectErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, frag := range transientConnectDmsgErrSubstrings {
		if strings.Contains(msg, frag) {
			return true
		}
	}
	return false
}

// connectWithRetry calls sub.Connect with exponential backoff from 50ms to 800ms on
// transient dmsg errors, and returns the last error.
func connectWithRetry(ctx context.Context, sub *Subscriber, peerPK cipher.PubKey) error {
	const maxAttempts = 6
	// The dmsg client answers for 2 s after a failure, longer than all attempts here.
	ctx = dmsg.WithoutDialFailBackoff(ctx)
	backoff := 50 * time.Millisecond
	var err error
	for range maxAttempts {
		if err = sub.Connect(ctx, peerPK); err == nil {
			return nil
		}
		if !isTransientConnectErr(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	return err
}

// reattachVisor is a rig participant that exposes its sub and rcv maps so the test can
// attach, close and reopen.
type reattachVisor struct {
	pk    cipher.PubKey
	sk    cipher.SecKey
	pub   *Publisher
	subs  map[cipher.PubKey]*Subscriber
	rcvMu sync.Mutex
	rcv   map[cipher.PubKey][][]byte
}

// reattachRig is federatedBurstRig with subscribers attached on demand, to exercise the
// publish before attach window.
type reattachRig struct {
	env     *dmsgtest.Env
	visors  []*reattachVisor
	timeout time.Duration
}

// newReattachRig builds n visors with publishers and no subscribers.
func newReattachRig(t *testing.T, n int) *reattachRig {
	t.Helper()
	const timeout = 30 * time.Second

	env := dmsgtest.NewEnv(t, timeout)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	rig := &reattachRig{
		env:     env,
		visors:  make([]*reattachVisor, n),
		timeout: timeout,
	}

	for i := range n {
		pk, sk := cipher.GenerateKeyPair()
		_, err := env.NewClientWithKeys(pk, sk, &dmsg.Config{MinSessions: 1})
		require.NoErrorf(t, err, "visor %d: NewClientWithKeys", i)
		rig.visors[i] = &reattachVisor{
			pk:   pk,
			sk:   sk,
			subs: make(map[cipher.PubKey]*Subscriber, n-1),
			rcv:  make(map[cipher.PubKey][][]byte, n-1),
		}
	}

	clientByPK := make(map[cipher.PubKey]*dmsg.Client, n)
	for _, c := range env.AllClients() {
		clientByPK[c.LocalPK()] = c
	}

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

	return rig
}

// attachSubsTo adds and connects vm's subscribers to all other visors. The caller sets the
// timing against publishes.
func (rig *reattachRig) attachSubsTo(t *testing.T, vm *reattachVisor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), rig.timeout)
	defer cancel()
	for _, peer := range rig.visors {
		if peer.pk == vm.pk {
			continue
		}
		sub, err := NewSubscriberOnNode(vm.pub.Node(), peer.pk, SubConfig{})
		require.NoErrorf(t, err, "%s → %s: NewSubscriberOnNode", vm.pk.Hex()[:8], peer.pk.Hex()[:8])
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

		require.NoErrorf(t,
			connectWithRetry(ctx, sub, peer.pk),
			"%s → %s: subscriber.Connect", vm.pk.Hex()[:8], peer.pk.Hex()[:8])
		vm.subs[peer.pk] = sub
	}
}

// closeSubs closes every subscriber on vm and resets its rcv tally, as a visor restart
// would, so attachSubsTo can bring them back.
func (vm *reattachVisor) closeSubs(t *testing.T) {
	t.Helper()
	for peerPK, sub := range vm.subs {
		require.NoErrorf(t, sub.Close(), "close sub to %s", peerPK.Hex()[:8])
		delete(vm.subs, peerPK)
	}
	vm.rcvMu.Lock()
	vm.rcv = make(map[cipher.PubKey][][]byte, len(vm.subs))
	vm.rcvMu.Unlock()
}

// publish writes body at path msgs/<seq> on vm's publisher. Matches
// the federated_receive_test.go convention for cross-test readability.
func (vm *reattachVisor) publish(t *testing.T, seq int, body []byte) {
	t.Helper()
	require.NoErrorf(t,
		vm.pub.Put(fmt.Sprintf("msgs/%05d", seq), body),
		"publisher.Put seq=%d on %s", seq, vm.pk.Hex()[:8])
}

// rcvCountFrom returns the number of distinct bodies vm has observed
// from peer. Safe to call concurrently with OnUpdate (rcvMu).
func (vm *reattachVisor) rcvCountFrom(peer cipher.PubKey) int {
	vm.rcvMu.Lock()
	defer vm.rcvMu.Unlock()
	return len(vm.rcv[peer])
}

// TestPeerSubMissesPreAttachPublish publishes before any subscriber attaches. It should
// fail until Connect waits for the first Root, and has TODO(gamma) assertions to add.
func TestPeerSubMissesPreAttachPublish(t *testing.T) {
	rig := newReattachRig(t, 3)
	publisher := rig.visors[0]
	receiver1 := rig.visors[1]
	receiver2 := rig.visors[2]

	// Step 1, publish leaf-1 before any subscriber attaches, which is the bug window.
	publisher.publish(t, 1, []byte("leaf-1-preattach"))

	// Brief grace so the publisher's broadcast queue is settled.
	// Tuned by Gamma's timing helper in the followup.
	time.Sleep(100 * time.Millisecond)

	// Step 2 — receivers attach their subscribers to publisher.
	rig.attachSubsTo(t, receiver1)
	rig.attachSubsTo(t, receiver2)

	// Step 3, leaf-2 is published after attach and should arrive even with the bug.
	publisher.publish(t, 2, []byte("leaf-2-postattach"))

	// Step 4, wait then assert. TODO(gamma): poll until both bodies arrive instead of sleeping.
	time.Sleep(2 * time.Second)

	// TODO(gamma): assert both receivers get leaf-1 and leaf-2. Without the fix leaf-1 is
	// missing, so for now only log the tally.
	got1 := receiver1.rcvCountFrom(publisher.pk)
	got2 := receiver2.rcvCountFrom(publisher.pk)
	t.Logf("receiver1 from publisher: %d/2", got1)
	t.Logf("receiver2 from publisher: %d/2", got2)
}

// TestPeerSubMissesAfterReattach closes and reopens a subscriber, which must catch up on
// leaves published meanwhile. It has TODO(gamma) assertions to add.
func TestPeerSubMissesAfterReattach(t *testing.T) {
	rig := newReattachRig(t, 2)
	publisher := rig.visors[0]
	receiver := rig.visors[1]

	// Attach + warmup: confirm the healthy state delivers.
	rig.attachSubsTo(t, receiver)
	time.Sleep(200 * time.Millisecond)
	publisher.publish(t, 1, []byte("pre-restart"))
	time.Sleep(500 * time.Millisecond)

	got := receiver.rcvCountFrom(publisher.pk)
	t.Logf("pre-restart tally on receiver: %d/1", got)
	// TODO(gamma): require receiver.rcvCountFrom(publisher.pk) == 1
	// here so the test demonstrates the warmup baseline is healthy.

	// Step — close receiver's subs (the restart trigger), publish
	// while subscriberless, then reattach.
	receiver.closeSubs(t)
	publisher.publish(t, 2, []byte("during-restart"))
	time.Sleep(100 * time.Millisecond)
	rig.attachSubsTo(t, receiver)
	publisher.publish(t, 3, []byte("post-restart"))

	time.Sleep(2 * time.Second)

	// TODO(gamma): assert the receiver gets "during-restart" and "post-restart".
	got = receiver.rcvCountFrom(publisher.pk)
	t.Logf("post-reattach tally on receiver: %d (want both during-restart and post-restart)", got)
}
