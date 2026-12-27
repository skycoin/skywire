package treestore

import (
	"bytes"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
)

// TestPublisherSelfHealsFillingTrapObject checks Cache.setFilling writes the value of a
// filling placeholder with no CXDS object, or the self-heal retry fails and the Root freezes.
func TestPublisherSelfHealsFillingTrapObject(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	n := nopNode(t) // cache ENABLED (default CacheMaxAmount), unlike the #4036 test
	skyPK := skycipher.PubKey(pk)
	if err := n.Share(skyPK); err != nil {
		t.Fatalf("Share: %v", err)
	}
	p := &Publisher{
		log: mustLogger(), cxoNode: n, pk: pk, sk: sk,
		root:         newMemNode(),
		allow:        newAllowState(nil),
		batchWindow:  10 * time.Millisecond,
		wakeup:       make(chan struct{}, 1),
		done:         make(chan struct{}),
		cleanupNudge: make(chan struct{}, 1),
		cleanupDone:  make(chan struct{}),
	}
	close(p.cleanupDone)

	c := p.cxoNode.Container()
	cxds := c.DB().CXDS()

	if err := p.Put("static/x", []byte("v1")); err != nil {
		t.Fatalf("Put(static/x): %v", err)
	}
	if err := p.Put("growing/n0", []byte("d0")); err != nil {
		t.Fatalf("Put(growing/n0): %v", err)
	}
	if err := p.publishIfDirty(); err != nil {
		t.Fatalf("first publishIfDirty: %v", err)
	}

	staticNode := p.root.subs["static"]
	if staticNode == nil || !staticNode.cached || staticNode.pubHash == (skycipher.SHA256{}) {
		t.Fatalf("expected static sub-node cached with a pubHash; got %+v", staticNode)
	}
	staticHash := staticNode.pubHash

	// Make the static sub-TreeNode filling with no backing, with a filler inc, cached rc zero,
	// and its object deleted from CXDS.
	fillCh := make(chan skyobject.Object, 1)
	if err := c.Want(staticHash, fillCh, 1); err != nil {
		t.Fatalf("Want(staticHash): %v", err)
	}
	if _, err := c.Inc(staticHash, -1<<20); err != nil {
		t.Fatalf("Inc(staticHash) down: %v", err)
	}
	if !c.Cached(staticHash) {
		t.Fatalf("expected staticHash retained as a filling cache item")
	}
	if _, _, err := cxds.Get(staticHash, 0); err == nil {
		if err := cxds.Del(staticHash); err != nil {
			t.Fatalf("Del(staticHash): %v", err)
		}
	}
	if _, _, err := cxds.Get(staticHash, 0); err != data.ErrNotFound {
		t.Fatalf("staticHash should be gone from CXDS; Get err=%v", err)
	}

	// Evict the parent "static" TreeEntry too, or the unchanged subtree is skipped and the walk
	// never reaches the trapped object.
	entryHash := staticTreeEntryHash(t, c, skyPK, sk)
	if _, err := c.Inc(entryHash, -1<<20); err != nil {
		t.Fatalf("Inc(entryHash) down: %v", err)
	}
	if _, _, err := cxds.Get(entryHash, 0); err == nil {
		if err := cxds.Del(entryHash); err != nil {
			t.Fatalf("Del(entryHash): %v", err)
		}
	}

	// Republish. The walk hits the trapped hash, and the self-heal must be able to Set it back.
	if err := p.Put("growing/n1", []byte("d1")); err != nil {
		t.Fatalf("Put(growing/n1): %v", err)
	}
	if err := p.publishIfDirty(); err != nil {
		t.Fatalf("republish should self-heal the filling-trap object, got: %v", err)
	}

	// The trapped object must be back in the store — proving Set (not just
	// Inc) re-materialized it via the setFilling repair.
	if _, _, err := cxds.Get(staticHash, 0); err != nil {
		t.Fatalf("staticHash should be restored by the setFilling repair: %v", err)
	}

	// The served Root must reflect the CURRENT tree, not a frozen one.
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		t.Fatalf("ActiveHead returned zero after publish")
	}
	r, err := c.LastRoot(skyPK, nonce)
	if err != nil {
		t.Fatalf("LastRoot: %v", err)
	}
	up, err := c.Unpack(skycipher.SecKey(sk), Registry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	defer up.Close() //nolint:errcheck

	var rootNode TreeNode
	if err := r.Refs[0].Value(up, &rootNode); err != nil {
		t.Fatalf("decode rootNode: %v", err)
	}
	served := make(map[string][]byte)
	if err := walkTree(up, &rootNode, "", served, nil); err != nil {
		t.Fatalf("walkTree (a dangling reference here means the Root is broken): %v", err)
	}

	want := map[string][]byte{
		"static/x":   []byte("v1"),
		"growing/n0": []byte("d0"),
		"growing/n1": []byte("d1"), // the advance a frozen Root would drop
	}
	for path, wantVal := range want {
		got, ok := served[path]
		if !ok {
			t.Errorf("served Root missing %q — Root is frozen (the pre-fix bug)", path)
			continue
		}
		if !bytes.Equal(got, wantVal) {
			t.Errorf("served Root %q = %q, want %q", path, got, wantVal)
		}
	}
	for path := range served {
		if _, ok := want[path]; !ok {
			t.Errorf("served Root has unexpected path %q", path)
		}
	}
}
