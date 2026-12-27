package treestore

import (
	"bytes"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
)

// nopNodeNoCache is nopNode with CacheMaxAmount=0, so a CXDS.Del is a real eviction, which
// the write-behind cache would otherwise hide.
func nopNodeNoCache(t *testing.T) *node.Node {
	t.Helper()
	cfg := node.NewConfig()
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""
	cfg.Config.InMemoryDB = true
	cfg.Config.CacheMaxAmount = 0 // switch the object cache off

	n, err := node.NewNode(cfg)
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Logf("node.Close: %v", err)
		}
	})
	return n
}

// TestPublisherSelfHealsEvictedCachedObject checks that when an object of a cached branch is
// gone from CXDS, publishRoot re-encodes it and does not freeze the Root forever.
func TestPublisherSelfHealsEvictedCachedObject(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	n := nopNodeNoCache(t)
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

	// Publish once. "static/x" stays unchanged across publishes so its
	// branch caches; "growing/n0" is the churning sibling.
	if err := p.Put("static/x", []byte("v1")); err != nil {
		t.Fatalf("Put(static/x): %v", err)
	}
	if err := p.Put("growing/n0", []byte("d0")); err != nil {
		t.Fatalf("Put(growing/n0): %v", err)
	}
	if err := p.publishIfDirty(); err != nil {
		t.Fatalf("first publishIfDirty: %v", err)
	}

	// "static" must now be cached with a real pubHash, so the next publish reuses it.
	staticNode := p.root.subs["static"]
	if staticNode == nil || !staticNode.cached || staticNode.pubHash == (skycipher.SHA256{}) {
		t.Fatalf("expected static sub-node cached with a non-zero pubHash after first publish; got %+v", staticNode)
	}
	staticTreeNodeHash := staticNode.pubHash

	// Evict both the static TreeEntry and its sub-TreeNode, so Save's walk descends into the
	// branch and hits a missing object.
	staticEntryHash := staticTreeEntryHash(t, c, skyPK, sk)

	for _, h := range []skycipher.SHA256{staticEntryHash, staticTreeNodeHash} {
		if _, _, err := cxds.Get(h, 0); err != nil {
			t.Fatalf("static branch object %s should exist before eviction: %v", h.Hex(), err)
		}
		if err := cxds.Del(h); err != nil {
			t.Fatalf("CXDS.Del(%s): %v", h.Hex(), err)
		}
		if _, _, err := cxds.Get(h, 0); err != data.ErrNotFound {
			t.Fatalf("static branch object %s should be gone after Del; Get err = %v (want ErrNotFound)", h.Hex(), err)
		}
	}

	// Republish after changing the sibling. It must return nil, because publishRoot clears the
	// encode cache, re-adds every object and retries once.
	if err := p.Put("growing/n1", []byte("d1")); err != nil {
		t.Fatalf("Put(growing/n1): %v", err)
	}
	if err := p.publishIfDirty(); err != nil {
		t.Fatalf("republish after eviction should self-heal, got: %v", err)
	}

	// Only the slow path re-adds the evicted sub-TreeNode, so its presence proves the self-heal.
	if _, _, err := cxds.Get(staticTreeNodeHash, 0); err != nil {
		t.Fatalf("static sub-TreeNode should be re-Added by the self-heal re-encode: %v", err)
	}

	// The served Root must reflect the CURRENT tree, not a frozen one.
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		t.Fatalf("ActiveHead returned zero after publish — root not persisted")
	}
	r, err := c.LastRoot(skyPK, nonce)
	if err != nil {
		t.Fatalf("LastRoot: %v", err)
	}
	if r == nil || len(r.Refs) == 0 {
		t.Fatalf("LastRoot returned empty root")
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
		t.Fatalf("walkTree: %v", err)
	}

	want := map[string][]byte{
		"static/x":   []byte("v1"),
		"growing/n0": []byte("d0"),
		"growing/n1": []byte("d1"), // the advance that a frozen Root would drop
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

// staticTreeEntryHash returns the hash of the root TreeEntry named "static" in the current
// Root.
func staticTreeEntryHash(t *testing.T, c *skyobject.Container, skyPK skycipher.PubKey, sk cipher.SecKey) skycipher.SHA256 {
	t.Helper()
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		nonce = 1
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
	ln, err := rootNode.Children.Len(up)
	if err != nil {
		t.Fatalf("Children.Len: %v", err)
	}
	for i := range ln {
		var te TreeEntry
		h, err := rootNode.Children.ValueByIndex(up, i, &te)
		if err != nil {
			t.Fatalf("ValueByIndex(%d): %v", i, err)
		}
		if te.Name == "static" {
			return h
		}
	}
	t.Fatalf("static TreeEntry not found in published root")
	return skycipher.SHA256{}
}
