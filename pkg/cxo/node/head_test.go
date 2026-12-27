package node

import (
	"container/list"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/node/log"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
)

// newTestFillHead wires the embedding chain (nodeHead, nodeFeed, nodeFeeds, Node) that
// fillHead.node() needs, leaving other fields zero.
func newTestFillHead(n *Node) *fillHead {
	feeds := &nodeFeeds{n: n}
	feed := &nodeFeed{fs: feeds}
	return &fillHead{nodeHead: &nodeHead{n: feed}}
}

// TestFillHead_maxParallel_FallbackUsesDocumentedDefault checks that a zero setting uses
// skyobject.MaxFillingParallel.
func TestFillHead_maxParallel_FallbackUsesDocumentedDefault(t *testing.T) {
	fh := newTestFillHead(&Node{maxFillingParallel: 0})
	if mp := fh.maxParallel(); mp != skyobject.MaxFillingParallel {
		t.Fatalf("maxParallel() fallback = %d, want skyobject.MaxFillingParallel = %d",
			mp, skyobject.MaxFillingParallel)
	}
}

// TestFillHead_maxParallel_ExplicitOverride checks that a non-zero setting passes through
// unclamped.
func TestFillHead_maxParallel_ExplicitOverride(t *testing.T) {
	for _, want := range []int{1, 5, 64, 1024, 4096} {
		fh := newTestFillHead(&Node{maxFillingParallel: want})
		if mp := fh.maxParallel(); mp != want {
			t.Fatalf("maxParallel() with operator-set %d = %d, want %d", want, mp, want)
		}
	}
}

// TestFillHead_maxParallel_NegativeFallsBack checks that a value <= 0 uses the default.
func TestFillHead_maxParallel_NegativeFallsBack(t *testing.T) {
	for _, in := range []int{-1, -100, 0} {
		fh := newTestFillHead(&Node{maxFillingParallel: in})
		if mp := fh.maxParallel(); mp != skyobject.MaxFillingParallel {
			t.Fatalf("maxParallel() with %d fell back to %d, want %d",
				in, mp, skyobject.MaxFillingParallel)
		}
	}
}

// TestKnownRoots_moveForward_KeepsNewerRoots checks that newer Roots keep their conn
// after a fill, or the next fill has no connections.
func TestKnownRoots_moveForward_KeepsNewerRoots(t *testing.T) {
	a, b := &Conn{}, &Conn{}
	k := knownRoots{}
	for _, seq := range []uint64{2, 0, 1} {
		k.addKnown(a, seq)
	}
	k.addKnown(b, 0)

	k.moveForward(1) // Root 0 filled

	if got := k[a]; len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("known of a = %v, want [1 2]", got)
	}
	if got := k[b]; len(got) != 0 {
		t.Fatalf("known of b = %v, want none", got)
	}
	if l := k.buildConnsList(1); l.Len() != 1 || l.Front().Value.(*Conn) != a {
		t.Fatalf("connections to fill Root 1 from = %d, want only a", l.Len())
	}
}

// TestFillHead_StaleReplyKeepsTheCount checks that a reply to an earlier filler leaves
// the current count alone, or the next fill fails.
func TestFillHead_StaleReplyKeepsTheCount(t *testing.T) {
	fh := newTestFillHead(&Node{Logger: log.NewLogger(log.NewConfig())})
	fh.fill, fh.requesting = 2, 1
	fh.fc, fh.rqo = list.New(), list.New()

	stale, name := &Conn{}, "-> tcp://stale"
	stale.str.Store(&name)
	fh.handleSuccess(doneRequest{c: stale, fill: 1})
	fh.handleRequestFailure(failedRequest{c: stale, fill: 1, err: ErrTimeout})

	if fh.requesting != 1 || fh.fc.Len() != 0 || fh.rqo.Len() != 0 {
		t.Fatalf("after stale replies: requesting=%d fc=%d rqo=%d, want 1 0 0",
			fh.requesting, fh.fc.Len(), fh.rqo.Len())
	}
}

// A peer that answers an object request with msg.Err does not hold that
// Root anymore. It stops being a source for the Root but stays connected.
func TestFillHead_notHeldKeepsConnection(t *testing.T) {
	c, name := &Conn{}, "peer"
	c.str.Store(&name)
	f := newTestFillHead(&Node{Logger: log.NewLogger(log.NewConfig())})
	f.cs = knownRoots{}
	f.cs.addKnown(c, 4)
	f.cs.addKnown(c, 5)
	f.fill, f.requesting, f.busy = 1, 1, map[*Conn]int{c: 1}
	f.rqo, f.fc = list.New(), list.New()

	f.handleRequestFailure(failedRequest{c, 1, 5, cipher.SHA256{1}, ErrNotHeld})

	got, ok := f.cs[c]
	if !ok {
		t.Fatal("the connection was dropped")
	}
	if len(got) != 1 || got[0] != 4 {
		t.Fatalf("known of the peer = %v, want [4]", got)
	}
	if f.rqo.Len() != 1 {
		t.Fatalf("%d objects queued, want the failed one back", f.rqo.Len())
	}
}
