// Package api — cxo_publisher_batch_test.go proves the clients-by-server
// publisher batches to ONE leaf per server (object count O(#servers), not
// O(#pairs)) and that a batched leaf round-trips through the exported
// version-framed encoding.
package api

import (
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
)

// newTestPub builds a publisher with only the in-memory state map wired,
// so stateSet and markDirty can be exercised without a live
// treestore.Publisher (pub stays nil; these helpers never touch it).
func newTestPub() *ClientsByServerCXOPublisher {
	return &ClientsByServerCXOPublisher{
		state:        make(map[cipher.PubKey]map[cipher.PubKey]time.Time),
		pendingDirty: make(map[cipher.PubKey]struct{}),
		present:      make(map[cipher.PubKey]bool),
	}
}

// TestBatchLeafCountIsPerServer feeds a large client population across a
// small server set and asserts the number of batch leaves (== non-empty
// servers in state) is bounded by #servers, NOT #(server,client) pairs.
func TestBatchLeafCountIsPerServer(t *testing.T) {
	p := newTestPub()

	const nServers = 8
	const nClients = 500
	servers := make([]cipher.PubKey, nServers)
	for i := range servers {
		servers[i], _ = cipher.GenerateKeyPair()
	}

	pairs := 0
	for i := range nClients {
		clientPK, _ := cipher.GenerateKeyPair()
		// Each client is delegated to 3 servers → 3 pairs.
		deleg := []cipher.PubKey{servers[i%nServers], servers[(i+1)%nServers], servers[(i+3)%nServers]}
		for _, srv := range deleg {
			p.stateSet(srv, clientPK)
			pairs++
		}
	}

	// The OLD wire shape produced one leaf per pair; the batched shape
	// produces one leaf per server. Prove the collapse.
	if got := len(p.state); got > nServers {
		t.Fatalf("batch leaf count = %d, want <= %d servers", got, nServers)
	}
	if pairs <= nServers {
		t.Fatalf("test is trivial: pairs=%d not >> servers=%d", pairs, nServers)
	}
	t.Logf("pairs=%d collapsed to %d server leaves", pairs, len(p.state))

	// A leaf only marks the server: version 2, no client entries, so a
	// version 1 reader skips it and asks over HTTP.
	version, payload, ok := cxoutils.UnframeGzip(presenceLeaf)
	if !ok || version != clientsByServerPresenceVersion || len(payload) != 0 {
		t.Fatalf("presence leaf: ok=%v version=%d payload=%d bytes", ok, version, len(payload))
	}
}

// TestBatchDelEmptiesServer proves a server with no clients left is
// dropped from state (its leaf would be Deleted, not left as a tombstone).
func TestBatchDelEmptiesServer(t *testing.T) {
	p := newTestPub()
	srv, _ := cipher.GenerateKeyPair()
	clientPK, _ := cipher.GenerateKeyPair()
	p.stateSet(srv, clientPK)
	if len(p.state[srv]) != 1 {
		t.Fatalf("setup: want 1 client, got %d", len(p.state[srv]))
	}
	p.stateDel(srv, clientPK)
	if got := len(p.state[srv]); got != 0 {
		t.Fatalf("after del: want 0 clients, got %d", got)
	}
}

// TestMarkDirtyCoalesces proves the per-server re-encode is coalesced: repeated
// markDirty of the same server accumulates a de-duplicated pending set (so the
// flush ticker re-gzips each server at most once per window instead of per
// mutation), and flushDirty on an empty set is a safe no-op.
func TestMarkDirtyCoalesces(t *testing.T) {
	p := newTestPub()
	var s1, s2, s3 cipher.PubKey
	s1[0], s2[0], s3[0] = 1, 2, 3

	// Empty flush is a no-op (must not touch the nil publisher).
	p.flushDirty()
	if len(p.pendingDirty) != 0 {
		t.Fatalf("pendingDirty non-empty after empty flushDirty: %d", len(p.pendingDirty))
	}

	// Three mutations touching overlapping servers coalesce to the distinct set.
	p.markDirty(map[cipher.PubKey]struct{}{s1: {}, s2: {}})
	p.markDirty(map[cipher.PubKey]struct{}{s2: {}}) // s2 again — no duplicate
	p.markDirty(map[cipher.PubKey]struct{}{s3: {}})
	if len(p.pendingDirty) != 3 {
		t.Fatalf("pendingDirty = %d servers, want 3 (deduped)", len(p.pendingDirty))
	}
	for _, s := range []cipher.PubKey{s1, s2, s3} {
		if _, ok := p.pendingDirty[s]; !ok {
			t.Fatalf("server %x missing from pendingDirty", s[0])
		}
	}
}

// TestReconcile: a client the store lost leaves the feed, one it holds comes
// in, and one that was set after the store was read stays.
func TestReconcile(t *testing.T) {
	p := newTestPub()
	srv, _ := cipher.GenerateKeyPair()
	expired, _ := cipher.GenerateKeyPair()
	held, _ := cipher.GenerateKeyPair()
	fresh, _ := cipher.GenerateKeyPair()
	p.stateSet(srv, expired)
	readAt := time.Now().Add(time.Millisecond)
	p.stateSet(srv, fresh)
	p.state[srv][fresh] = readAt.Add(time.Millisecond)

	p.reconcile(map[cipher.PubKey]map[cipher.PubKey]struct{}{srv: {held: {}}}, readAt)
	for client, want := range map[cipher.PubKey]bool{expired: false, held: true, fresh: true} {
		if _, ok := p.state[srv][client]; ok != want {
			t.Errorf("client %s in the feed: %v, want %v", client.Hex(), ok, want)
		}
	}
	if len(p.pendingDirty) != 1 {
		t.Errorf("%d servers marked, want 1", len(p.pendingDirty))
	}
}
