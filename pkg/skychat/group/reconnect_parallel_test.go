// Package group pkg/skychat/group/reconnect_parallel_test.go c3-app-chat
package group

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// Members that accept a connection and never answer must not hold back the
// reconnect to the member after them.
func TestTryReconnectPeers_SilentPeersDoNotDelayOthers(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	m := newStateTestManager(t, me)
	id := uuid.NewString()
	sess := newRosterSession(t, me, sk, Record{ID: id, OwnerPK: mustPK(t), Role: RoleMember})
	sess.cfg.PeerAddrs = map[cipher.PubKey]string{}

	const peerCount = 4
	dialed := make(chan struct{}, peerCount)
	var peers []cipher.PubKey
	for range peerCount {
		silent, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = silent.Close() }) //nolint:errcheck
		go func() {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			dialed <- struct{}{}
			t.Cleanup(func() { _ = conn.Close() }) //nolint:errcheck
		}()
		pk := mustPK(t)
		sub, err := treestore.NewSubscriberTCP("", pk, treestore.SubConfig{InMemoryDB: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck
		sess.peerSubs[pk] = sub
		sess.peerLastInboundNs[pk] = new(atomic.Int64)
		sess.cfg.PeerAddrs[pk] = silent.Addr().String()
		peers = append(peers, pk)
	}

	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		m.tryReconnectPeers(ctx, sess, id, peers)
	}()
	deadline := time.After(reconnectAttemptTimeout / 3)
	for i := range peerCount {
		select {
		case <-dialed:
		case <-deadline:
			t.Errorf("only %d of %d peers dialed", i, peerCount)
			cancel()
			<-finished
			return
		}
	}
	cancel()
	<-finished
}
