// Pins that a restarted publisher rebuilds its tree from the last Root, or its first Put
// would publish a truncated tree and subscribers would drop all older leaves.
package treestore

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// fileBackedNode builds a CXO node persisted under dataDir, since the in-memory one does not
// survive Close and reopen.
func fileBackedNode(t *testing.T, dataDir string, sk cipher.SecKey) *node.Node {
	t.Helper()
	cfg := node.NewConfig()
	cfg.SecKey = skycipher.SecKey(sk)
	cfg.Config = skyobject.NewConfig()
	cfg.Config.DataDir = dataDir
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""
	n, err := node.NewNode(cfg)
	if err != nil {
		t.Fatalf("NewNode(%q): %v", dataDir, err)
	}
	return n
}

// closePublisher closes the publisher and then the node, failing the test on any error.
func closePublisher(t *testing.T, p *Publisher) {
	t.Helper()
	if err := p.Close(); err != nil {
		t.Fatalf("publisher.Close: %v", err)
	}
}

func TestPublisherHydrateFreshNodeNoOp(t *testing.T) {
	// A new DataDir has no Root, so hydrateFromContainer must return no error and leave p.root
	// empty.
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()

	n := fileBackedNode(t, filepath.Join(dir, "node"), sk)
	defer func() {
		_ = n.Close() //nolint:errcheck
	}()

	p, err := New(n, sk, Config{BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closePublisher(t, p)

	// Empty tree → root has no leaves and no sub-trees.
	if got := len(p.root.leaves); got != 0 {
		t.Errorf("fresh publisher: expected zero leaves, got %d", got)
	}
	if got := len(p.root.subs); got != 0 {
		t.Errorf("fresh publisher: expected zero sub-trees, got %d", got)
	}
}

func TestPublisherHydrateRebuildsTreeAcrossRestart(t *testing.T) {
	// Publish, close, reopen on the same DataDir, and the new tree must match the old one.
	dataDir := t.TempDir()
	nodeDir := filepath.Join(dataDir, "node")
	_, sk := cipher.GenerateKeyPair()

	// Three leaves at root level and nested, to cover leaf and sub-tree hydration.
	n1 := fileBackedNode(t, nodeDir, sk)
	p1, err := New(n1, sk, Config{BatchWindow: 10 * time.Millisecond})
	if err != nil {
		_ = n1.Close() //nolint:errcheck
		t.Fatalf("New (instance 1): %v", err)
	}
	puts := []struct {
		path  string
		value []byte
	}{
		{"alpha", []byte("alpha-value")},
		{"beta/one", []byte("beta-one-value")},
		{"beta/two", []byte("beta-two-value")},
	}
	for _, put := range puts {
		if err := p1.Put(put.path, put.value); err != nil {
			_ = p1.Close() //nolint:errcheck
			_ = n1.Close() //nolint:errcheck
			t.Fatalf("Put(%q): %v", put.path, err)
		}
	}
	if err := p1.Flush(); err != nil {
		_ = p1.Close() //nolint:errcheck
		_ = n1.Close() //nolint:errcheck
		t.Fatalf("Flush: %v", err)
	}
	if err := p1.Close(); err != nil {
		_ = n1.Close() //nolint:errcheck
		t.Fatalf("publisher.Close: %v", err)
	}
	if err := n1.Close(); err != nil {
		t.Fatalf("node.Close: %v", err)
	}

	// Same key and DataDir, so the tree is rebuilt before runLoop starts.
	n2 := fileBackedNode(t, nodeDir, sk)
	defer func() {
		_ = n2.Close() //nolint:errcheck
	}()
	p2, err := New(n2, sk, Config{BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("New (instance 2): %v", err)
	}
	defer closePublisher(t, p2)

	// Verify leaf reachable at root and via the nested sub-tree.
	if got, ok := p2.Get("alpha"); !ok || !bytes.Equal(got, []byte("alpha-value")) {
		t.Errorf("Get(alpha): ok=%v got=%q want=%q", ok, got, "alpha-value")
	}
	if got, ok := p2.Get("beta/one"); !ok || !bytes.Equal(got, []byte("beta-one-value")) {
		t.Errorf("Get(beta/one): ok=%v got=%q want=%q", ok, got, "beta-one-value")
	}
	if got, ok := p2.Get("beta/two"); !ok || !bytes.Equal(got, []byte("beta-two-value")) {
		t.Errorf("Get(beta/two): ok=%v got=%q want=%q", ok, got, "beta-two-value")
	}
}

func TestPublisherHydrateNextPublishContainsHistoricalLeaves(t *testing.T) {
	// The first publish after reopen must hold old leaves and the new one, or subscribers get
	// delete events for the old ones.
	dataDir := t.TempDir()
	nodeDir := filepath.Join(dataDir, "node")
	pk, sk := cipher.GenerateKeyPair()

	n1 := fileBackedNode(t, nodeDir, sk)
	p1, err := New(n1, sk, Config{BatchWindow: 10 * time.Millisecond})
	if err != nil {
		_ = n1.Close() //nolint:errcheck
		t.Fatalf("New (instance 1): %v", err)
	}
	for _, path := range []string{"msgs/one", "msgs/two"} {
		if err := p1.Put(path, []byte(path+"-body")); err != nil {
			_ = p1.Close() //nolint:errcheck
			_ = n1.Close() //nolint:errcheck
			t.Fatalf("Put(%q): %v", path, err)
		}
	}
	if err := p1.Flush(); err != nil {
		_ = p1.Close() //nolint:errcheck
		_ = n1.Close() //nolint:errcheck
		t.Fatalf("Flush: %v", err)
	}
	_ = p1.Close() //nolint:errcheck
	_ = n1.Close() //nolint:errcheck

	n2 := fileBackedNode(t, nodeDir, sk)
	defer func() {
		_ = n2.Close() //nolint:errcheck
	}()
	p2, err := New(n2, sk, Config{BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("New (instance 2): %v", err)
	}
	defer closePublisher(t, p2)

	// The new Root must contain msgs/one, msgs/two and msgs/three.
	if err := p2.Put("msgs/three", []byte("msgs/three-body")); err != nil {
		t.Fatalf("Put(msgs/three): %v", err)
	}
	if err := p2.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Read the latest Root and walk its tree to compare against the
	// expected leaf set.
	c := p2.cxoNode.Container()
	skyPK := skycipher.PubKey(pk)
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
	defer func() {
		_ = up.Close() //nolint:errcheck
	}()

	var rootNode TreeNode
	if err := r.Refs[0].Value(up, &rootNode); err != nil {
		t.Fatalf("decode rootNode: %v", err)
	}
	walked := make(map[string][]byte)
	if err := walkTree(up, &rootNode, "", walked, nil); err != nil {
		t.Fatalf("walkTree: %v", err)
	}

	want := map[string][]byte{
		"msgs/one":   []byte("msgs/one-body"),
		"msgs/two":   []byte("msgs/two-body"),
		"msgs/three": []byte("msgs/three-body"),
	}
	for path, wantVal := range want {
		got, ok := walked[path]
		if !ok {
			t.Errorf("post-restart Root missing %q (this is the pre-fix bug)", path)
			continue
		}
		if !bytes.Equal(got, wantVal) {
			t.Errorf("post-restart Root %q: got %q want %q", path, got, wantVal)
		}
	}
	for path := range walked {
		if _, ok := want[path]; !ok {
			t.Errorf("post-restart Root has unexpected path %q", path)
		}
	}
}

func TestHydrateMemNodeWalksLeavesAndSubTrees(t *testing.T) {
	// Test hydrateMemNode directly with a leaf and a sub-tree, without the restart machinery.
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()

	n := fileBackedNode(t, dir, sk)
	defer func() {
		_ = n.Close() //nolint:errcheck
	}()

	c := n.Container()
	up, err := c.Unpack(skycipher.SecKey(sk), Registry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	defer func() {
		_ = up.Close() //nolint:errcheck
	}()

	// Build inner TreeNode (one leaf), then outer TreeNode (one leaf
	// at the root + an entry whose Sub points at inner).
	innerLeaf := TreeEntry{Name: "deep", Leaf: []byte("deep-value")}
	innerNode := TreeNode{}
	if err := innerNode.Children.AppendValues(up, innerLeaf); err != nil {
		t.Fatalf("inner.AppendValues: %v", err)
	}
	var innerRef registry.Ref
	if err := innerRef.SetValue(up, &innerNode); err != nil {
		t.Fatalf("inner.SetValue: %v", err)
	}

	outerLeaf := TreeEntry{Name: "alpha", Leaf: []byte("alpha-value")}
	outerSub := TreeEntry{Name: "beta", Sub: innerRef}
	outerNode := TreeNode{}
	if err := outerNode.Children.AppendValues(up, outerLeaf, outerSub); err != nil {
		t.Fatalf("outer.AppendValues: %v", err)
	}

	dest := newMemNode()
	var dropped []string
	if err := hydrateMemNode(up, &outerNode, dest, &dropped, "", false); err != nil {
		t.Fatalf("hydrateMemNode: %v", err)
	}
	if len(dropped) != 0 {
		t.Fatalf("hydrateMemNode: unexpected dropped refs on intact tree: %v", dropped)
	}
	if got, want := string(dest.leaves["alpha"]), "alpha-value"; got != want {
		t.Errorf("dest.leaves[alpha]: got %q want %q", got, want)
	}
	beta, ok := dest.subs["beta"]
	if !ok {
		t.Fatalf("dest.subs[beta]: missing")
	}
	if got, want := string(beta.leaves["deep"]), "deep-value"; got != want {
		t.Errorf("dest.subs[beta].leaves[deep]: got %q want %q", got, want)
	}
}

// TestHydrateMemNodeSkipsDanglingSubRef checks a Sub.Hash with no CXDS object is skipped and
// listed in dropped with no error, and the sibling leaf survives.
func TestHydrateMemNodeSkipsDanglingSubRef(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()

	n := fileBackedNode(t, dir, sk)
	defer func() {
		_ = n.Close() //nolint:errcheck
	}()

	c := n.Container()
	up, err := c.Unpack(skycipher.SecKey(sk), Registry)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	defer func() {
		_ = up.Close() //nolint:errcheck
	}()

	// A real leaf plus a sub-entry pointing at an object that was never
	// saved through the pack — Value() on it resolves to ErrNotFound.
	ghostHash := skycipher.SumSHA256([]byte("ghost-treenode-never-saved"))
	goodLeaf := TreeEntry{Name: "alpha", Leaf: []byte("alpha-value")}
	danglingSub := TreeEntry{Name: "ghost", Sub: registry.Ref{Hash: ghostHash}}
	outerNode := TreeNode{}
	if err := outerNode.Children.AppendValues(up, goodLeaf, danglingSub); err != nil {
		t.Fatalf("outer.AppendValues: %v", err)
	}

	dest := newMemNode()
	var dropped []string
	if err := hydrateMemNode(up, &outerNode, dest, &dropped, "", false); err != nil {
		t.Fatalf("hydrateMemNode: dangling sub-ref must not abort the walk: %v", err)
	}
	if got, want := string(dest.leaves["alpha"]), "alpha-value"; got != want {
		t.Errorf("intact sibling leaf lost: got %q want %q", got, want)
	}
	if _, ok := dest.subs["ghost"]; ok {
		t.Errorf("dangling subtree should have been skipped, not materialized")
	}
	if len(dropped) != 1 {
		t.Fatalf("dropped: got %v, want exactly one entry naming the ghost ref", dropped)
	}
	if !bytes.Contains([]byte(dropped[0]), []byte("ghost")) ||
		!bytes.Contains([]byte(dropped[0]), []byte(ghostHash.Hex()[:16])) {
		t.Errorf("dropped entry should name the path and culprit hash: %q", dropped[0])
	}
}
