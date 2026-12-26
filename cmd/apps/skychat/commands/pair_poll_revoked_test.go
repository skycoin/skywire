// Package commands cmd/apps/skychat/commands/pair_poll_revoked_test.go c4-app-chat
package commands

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pairPollFake stands in for the visor RPC: a fixed inbox window and a fixed
// pair listing. Built on visorAPIShim so it satisfies visorapi.API without
// implementing the rest; only the two methods the poller calls are live.
type pairPollFake struct {
	visorAPIShim
	msgs  []visorapi.PairMessage
	pairs []visorapi.PairInfo
}

func (f *pairPollFake) PairPoll(time.Time) ([]visorapi.PairMessage, error) { return f.msgs, nil }
func (f *pairPollFake) PairList() ([]visorapi.PairInfo, error)             { return f.pairs, nil }

// withPairRPC swaps the package-level pair RPC client for the test and
// restores it on cleanup.
func withPairRPC(t *testing.T, api visorapi.API) {
	t.Helper()
	pairRPCMu.Lock()
	prev := pairRPC
	pairRPC = api
	pairRPCMu.Unlock()
	t.Cleanup(func() {
		pairRPCMu.Lock()
		pairRPC = prev
		pairRPCMu.Unlock()
	})
}

// TestPairPollSkipsRevokedPeers: the first read delivers the visor's whole
// inbox, but not the messages of a pair whose conversation the user deleted.
func TestPairPollSkipsRevokedPeers(t *testing.T) {
	withChatLog(t)
	prevHub := hub
	hub = newSSEHub()
	t.Cleanup(func() { hub = prevHub })

	gone, _ := cipher.GenerateKeyPair()
	live, _ := cipher.GenerateKeyPair()
	base := time.Date(2026, 5, 18, 9, 0, 0, 0, time.UTC)

	fake := &pairPollFake{
		msgs: []visorapi.PairMessage{
			{PeerPK: gone, Text: "old message of the deleted chat", TS: base.Add(1 * time.Second), ID: "g1"},
			{PeerPK: live, Text: "hello", TS: base.Add(2 * time.Second), ID: "l1"},
		},
		pairs: []visorapi.PairInfo{
			{PeerPK: gone, Status: pairing.StatusRevoked},
			{PeerPK: live, Status: pairing.StatusActive},
		},
	}
	withPairRPC(t, fake)

	var in pairInboxReader
	in.read()
	// The second read finds the same inbox and nothing new in it.
	in.read()

	ch, unsubscribe := hub.subscribe()
	defer unsubscribe()
	sawLive := false
	for _, m := range drain(ch) {
		if strings.Contains(m, gone.Hex()) {
			t.Errorf("a revoked pair's message was re-broadcast: %s", m)
		}
		if strings.Contains(m, live.Hex()) {
			sawLive = true
		}
	}
	if !sawLive {
		t.Error("a live pair's message was dropped by the revoked filter")
	}

	// And the structured /events ring carries the same split.
	hub.mu.Lock()
	for i := 0; i < hub.eventsLen; i++ {
		ev := hub.events[i]
		if ev.Channel == channelPair && ev.From == gone.Hex() {
			t.Errorf("a revoked pair's event was recorded: %+v", ev)
		}
	}
	n := hub.eventsLen
	hub.mu.Unlock()
	if n != 1 {
		t.Errorf("/events ring holds %d events, want 1 (the live peer's)", n)
	}
}

// TestRevokedPairSetOnlyListsRevoked: the filter key is the record's status,
// not presence in the listing — revoked records are kept for audit and DO
// appear in PairList, which is precisely how they used to pass for live.
func TestRevokedPairSetOnlyListsRevoked(t *testing.T) {
	revoked, _ := cipher.GenerateKeyPair()
	active, _ := cipher.GenerateKeyPair()
	pending, _ := cipher.GenerateKeyPair()

	withPairRPC(t, &pairPollFake{pairs: []visorapi.PairInfo{
		{PeerPK: revoked, Status: pairing.StatusRevoked},
		{PeerPK: active, Status: pairing.StatusActive},
		{PeerPK: pending, Status: pairing.StatusPending},
	}})

	set := revokedPairSet()
	if len(set) != 1 || !set[revoked.Hex()] {
		t.Fatalf("revokedPairSet = %v, want only %s", set, revoked.Hex())
	}
}

// TestRevokedPairSetEmptyWithoutRPC: a dead RPC listing must degrade to "no
// revoked peers", never to "drop everything".
func TestRevokedPairSetEmptyWithoutRPC(t *testing.T) {
	withPairRPC(t, nil)
	if set := revokedPairSet(); len(set) != 0 {
		t.Fatalf("revokedPairSet with no RPC = %v, want empty", set)
	}
}

// TestPairPollKeepsMessagesOnce: a pair message lands in the history, does not
// come back after the user deleted it, and a peer whose clock is ahead does
// not hide the messages of others.
func TestPairPollKeepsMessagesOnce(t *testing.T) {
	withChatLog(t)
	restoreHistoryStore(t)
	historyStore = newTempStore(t, history.DefaultLimits())
	prevHub := hub
	hub = newSSEHub()
	t.Cleanup(func() { hub = prevHub })

	ahead, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	now := time.Now().UTC()
	fake := &pairPollFake{msgs: []visorapi.PairMessage{{PeerPK: ahead, Text: "from the future", TS: now.Add(time.Hour), ID: "a1"}}}
	withPairRPC(t, fake)
	var in pairInboxReader
	in.read()
	fake.msgs = append(fake.msgs, visorapi.PairMessage{PeerPK: peer, Text: "hello", TS: now, ID: "p1"})
	in.read()

	stored, err := historyStore.ListByPeer(peer.Hex(), 0)
	if err != nil || len(stored) != 1 || !stored[0].Pair || stored[0].Outgoing || stored[0].Text != "hello" {
		t.Fatalf("stored = %+v, %v, want the pair message", stored, err)
	}
	if early, _ := historyStore.ListByPeer(ahead.Hex(), 0); len(early) != 1 || early[0].Timestamp.After(time.Now()) { //nolint:errcheck
		t.Errorf("stored = %+v, want one message that is not in the future", early)
	}

	if _, err := historyStore.DeletePeer(peer.Hex()); err != nil {
		t.Fatal(err)
	}
	// A restarted skychat reads the same inbox with nothing handled yet.
	var restarted pairInboxReader
	restarted.read()
	if again, _ := historyStore.ListByPeer(peer.Hex(), 0); len(again) != 0 { //nolint:errcheck
		t.Errorf("a deleted message came back: %+v", again)
	}
}

// TestPairMessageSentIsStoredAndDeletable: what we send over the feed is in
// our history, and /delete retracts it through the feed.
func TestPairMessageSentIsStoredAndDeletable(t *testing.T) {
	fake := &pairHandlersAPI{}
	withPairHandlerEnv(t, fake)
	restoreHistoryStore(t)
	historyStore = newTempStore(t, history.DefaultLimits())
	peer := mustPK(t)

	rr := httptest.NewRecorder()
	pairItemHandler(context.Background())(rr, httptest.NewRequest(http.MethodPost, "/pair/"+peer.Hex()+"/message", strings.NewReader(`{"text":"over the feed"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body %q", rr.Code, rr.Body.String())
	}
	stored, err := historyStore.ListByPeer(peer.Hex(), 0)
	if err != nil || len(stored) != 1 || !stored[0].Outgoing || !stored[0].Pair {
		t.Fatalf("stored = %+v, %v, want the sent message", stored, err)
	}

	rr = httptest.NewRecorder()
	deleteHandler(context.Background())(rr, httptest.NewRequest(http.MethodPost, "/delete",
		strings.NewReader(`{"pk":"`+peer.Hex()+`","id":"`+stored[0].ID+`"}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body %q", rr.Code, rr.Body.String())
	}
	if left, _ := historyStore.ListByPeer(peer.Hex(), 0); len(left) != 0 { //nolint:errcheck
		t.Errorf("left = %+v, want nothing", left)
	}
}
