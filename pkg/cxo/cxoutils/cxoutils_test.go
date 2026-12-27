// Regression tests for RemoveRootObjects when the walk has gaps.
package cxoutils

import (
	"testing"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

type tinyValue struct {
	N uint32
}

var tinyRegistry = registry.NewRegistry(func(r *registry.Reg) {
	r.Register("test.tinyValue", tinyValue{})
})

func newTestContainer(t *testing.T) *skyobject.Container {
	t.Helper()
	cfg := skyobject.NewConfig()
	cfg.InMemoryDB = true
	c, err := skyobject.NewContainer(cfg)
	if err != nil {
		t.Fatalf("NewContainer: %v", err)
	}
	return c
}

// saveRoots publishes n Roots with changing payloads, so each holds a unique object for
// cleanup to remove.
func saveRoots(t *testing.T, c *skyobject.Container, pk cipher.PubKey, sk cipher.SecKey, nonce uint64, n int) {
	t.Helper()
	if err := c.AddFeed(pk); err != nil {
		t.Fatalf("AddFeed: %v", err)
	}
	if err := c.AddHead(pk, nonce); err != nil {
		t.Fatalf("AddHead: %v", err)
	}
	up, err := c.Unpack(sk, tinyRegistry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	defer up.Close() //nolint:errcheck
	r := &registry.Root{Pub: pk, Nonce: nonce}
	for i := range n {
		sch, serr := tinyRegistry.SchemaByName("test.tinyValue")
		if serr != nil {
			t.Fatalf("SchemaByName: %v", serr)
		}
		var dyn registry.Dynamic
		if verr := dyn.SetValue(up, &tinyValue{N: uint32(i + 1)}); verr != nil { //nolint:gosec
			t.Fatalf("SetValue #%d: %v", i, verr)
		}
		dyn.Schema = sch.Reference()
		r.Refs = []registry.Dynamic{dyn}
		if serr := c.Save(up, r); serr != nil {
			t.Fatalf("Save #%d: %v", i, serr)
		}
	}
}

// TestRemoveRootObjectsSurvivesMissingMidSeq checks that a missing seq does not stop
// older Roots from being deleted, leaving exactly keepLast.
func TestRemoveRootObjectsSurvivesMissingMidSeq(t *testing.T) {
	c := newTestContainer(t)
	defer c.Close() //nolint:errcheck
	pk, sk := cipher.GenerateKeyPair()
	const nonce = uint64(42)
	const total = 6

	saveRoots(t, c, pk, sk, nonce, total)

	// Sanity: the head's last seq should now be total-1 = 5.
	last, err := c.LastRootSeq(pk, nonce)
	if err != nil {
		t.Fatalf("LastRootSeq before: %v", err)
	}
	if last != total-1 {
		t.Fatalf("last seq: want %d got %d", total-1, last)
	}

	// Punch a hole at seq 2, as a partly finished earlier cleanup would.
	if err = c.DelRoot(pk, nonce, 2); err != nil {
		t.Fatalf("seed DelRoot(2): %v", err)
	}

	// keepLast=1: must clear every seq except the last (5).
	if err = RemoveRootObjects(c, 1); err != nil {
		t.Fatalf("RemoveRootObjects: %v", err)
	}

	// DelRoot is the only public way to ask whether a seq exists, so expect ErrNotFound.
	for _, seq := range []uint64{0, 1, 3, 4} {
		err = c.DelRoot(pk, nonce, seq)
		if err != data.ErrNotFound {
			t.Errorf("seq %d: expected ErrNotFound after sweep, got %v", seq, err)
		}
	}
	// Seq 5 must survive — LastRootSeq still returns it.
	last, err = c.LastRootSeq(pk, nonce)
	if err != nil {
		t.Fatalf("LastRootSeq after: %v", err)
	}
	if last != total-1 {
		t.Fatalf("last seq after sweep: want %d got %d", total-1, last)
	}
}

// TestRemoveRootObjectsKeepsNewestStored checks that keepLast counts stored Roots, even
// with a hole below the newest.
func TestRemoveRootObjectsKeepsNewestStored(t *testing.T) {
	c := newTestContainer(t)
	defer c.Close() //nolint:errcheck
	pk, sk := cipher.GenerateKeyPair()
	const nonce = uint64(7)
	saveRoots(t, c, pk, sk, nonce, 6)
	if err := c.DelRoot(pk, nonce, 2); err != nil {
		t.Fatalf("seed DelRoot(2): %v", err)
	}

	if err := RemoveRootObjects(c, 2); err != nil {
		t.Fatalf("RemoveRootObjects: %v", err)
	}
	seqs, err := c.RootSeqs(pk, nonce)
	if err != nil {
		t.Fatalf("RootSeqs: %v", err)
	}
	if len(seqs) != 2 || seqs[0] != 4 || seqs[1] != 5 {
		t.Fatalf("stored seqs after sweep: want [4 5], got %v", seqs)
	}
}
