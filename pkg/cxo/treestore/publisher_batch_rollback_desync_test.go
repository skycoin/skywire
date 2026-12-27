package treestore

import (
	"path/filepath"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// TestPublisherBatchRollbackDesyncFreeze uses bbolt, whose rolled back batch drops objects
// that stay in the cache. The retried publish must still store all a Root refers to in CXDS.
func TestPublisherBatchRollbackDesyncFreeze(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()

	// bbolt-backed node with the object cache ENABLED (production shape).
	n := fileBackedNode(t, filepath.Join(dir, "node"), sk)
	defer func() { _ = n.Close() }() //nolint:errcheck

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
	staticTreeNodeHash := staticNode.pubHash
	staticEntryHash := staticTreeEntryHash(t, c, skyPK, sk)

	// Evict the static branch from both cache and CXDS, so attempt-1 hits a missing object and
	// its batch rolls back.
	for _, h := range []skycipher.SHA256{staticEntryHash, staticTreeNodeHash} {
		if _, err := c.Inc(h, -1<<20); err != nil { // drop cache rc → evict from c.is
			t.Fatalf("Inc(%s) down: %v", h.Hex(), err)
		}
		if _, _, err := cxds.Get(h, 0); err == nil {
			if err := cxds.Del(h); err != nil {
				t.Fatalf("CXDS.Del(%s): %v", h.Hex(), err)
			}
		}
		if _, _, err := cxds.Get(h, 0); err != data.ErrNotFound {
			t.Fatalf("static object %s should be gone; Get err=%v", h.Hex(), err)
		}
	}

	// Advance the churning sibling so attempt-1 writes new objects before the rollback, which
	// orphans them in c.is.
	if err := p.Put("growing/n1", []byte("d1")); err != nil {
		t.Fatalf("Put(growing/n1): %v", err)
	}
	if err := p.publishIfDirty(); err != nil {
		t.Fatalf("republish (self-heal path) returned error: %v", err)
	}

	// Root must have advanced to include growing/n1.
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

	// Every TreeNode the Root references must be in CXDS itself, not only in the write-behind
	// cache, so check each one against CXDS.
	up, err := c.Unpack(skycipher.SecKey(sk), Registry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	defer up.Close() //nolint:errcheck

	hashes := map[skycipher.SHA256]string{}
	if err := collectTreeNodeHashes(up, r.Refs[0].Hash, "", hashes); err != nil {
		t.Fatalf("collectTreeNodeHashes: %v", err)
	}

	var missing []string
	for h, path := range hashes {
		if _, _, err := cxds.Get(h, 0); err != nil {
			missing = append(missing, path+" ("+h.Hex()[:16]+"): "+err.Error())
		}
	}
	if len(missing) != 0 {
		t.Fatalf("published Root references %d object(s) absent from the CXDS — "+
			"the batch-rollback desync freeze (a subscriber filling this Root, or "+
			"this publisher after the orphaned cache entries evict, wedges on "+
			"\"not found\"):\n  %v", len(missing), missing)
	}
}

// collectTreeNodeHashes records the hash of every TreeNode in the Root, keyed by path.
// Leaves are inline in TreeEntry, so only TreeNodes must exist in CXDS.
func collectTreeNodeHashes(up registry.Pack, nodeHash skycipher.SHA256, path string, out map[skycipher.SHA256]string) error {
	if nodeHash == (skycipher.SHA256{}) {
		return nil
	}
	label := path
	if label == "" {
		label = "<root>"
	}
	out[nodeHash] = label

	// Decode through the pack, which still sees cached orphans. The caller checks CXDS.
	var node TreeNode
	ref := registry.Ref{Hash: nodeHash}
	if err := ref.Value(up, &node); err != nil {
		// Node object itself is unfetchable; recorded above, caller reports it.
		return nil //nolint:nilerr
	}
	ln, err := node.Children.Len(up)
	if err != nil {
		return nil //nolint:nilerr
	}
	for i := range ln {
		var te TreeEntry
		if _, err := node.Children.ValueByIndex(up, i, &te); err != nil {
			continue
		}
		if len(te.Leaf) > 0 || te.Sub.Hash == (skycipher.SHA256{}) {
			continue
		}
		childPath := te.Name
		if path != "" {
			childPath = path + "/" + te.Name
		}
		if err := collectTreeNodeHashes(up, te.Sub.Hash, childPath, out); err != nil {
			return err
		}
	}
	return nil
}
