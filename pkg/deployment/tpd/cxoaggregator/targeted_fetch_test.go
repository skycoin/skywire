package cxoaggregator

import (
	"github.com/google/uuid"

	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// newInMemNode builds an in-memory CXO Node without listeners, for unit tests.
func newInMemNode(t *testing.T) *node.Node {
	t.Helper()
	cfg := node.NewConfig()
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""
	cfg.Config.InMemoryDB = true
	n, err := node.NewNode(cfg)
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	t.Cleanup(func() {
		if err := n.Close(); err != nil {
			t.Logf("node close: %v", err)
		}
	})
	return n
}

// buildBigRoot publishes a busy visor's Root, a tp-list leaf plus a bulky telemetry subtree.
// It returns the source container, the Root and the reporter PK.
func buildBigRoot(t *testing.T, nTransports, nTelemetry int) (*skyobject.Container, *registry.Root, cipher.PubKey) {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	pub, err := treestore.New(newInMemNode(t), sk, treestore.Config{BatchWindow: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("treestore.New: %v", err)
	}
	t.Cleanup(func() {
		if err := pub.Close(); err != nil {
			t.Logf("publisher close: %v", err)
		}
	})

	// tp-list: the full transport set as one inlined snapshot leaf, compact form.
	compact := make([]transport.CompactEntry, 0, nTransports)
	for range nTransports {
		remote, _ := cipher.GenerateKeyPair()
		compact = append(compact, transport.CompactEntry{Remote: remote, Type: types.Type("stcpr")})
	}
	leaf, err := json.Marshal(transportListLeaf{Version: "v-test", Compact: compact})
	if err != nil {
		t.Fatalf("marshal tp-list: %v", err)
	}
	if err := pub.Put(tpdListLeafName, leaf); err != nil {
		t.Fatalf("Put tp-list: %v", err)
	}

	// A bulky telemetry subtree: this is the part whose whole-Root fill
	// times out in production. The targeted fetch must NOT need any of it.
	for i := range nTelemetry {
		snap, err := json.Marshal(liveSnapshot{SentBytes: uint64(i), RecvBytes: uint64(i), SampledAt: time.Now().UTC(), Type: "stcpr"})
		if err != nil {
			t.Fatalf("marshal telemetry: %v", err)
		}
		path := fmt.Sprintf("transports/%040x-telemetry-%d/current", i, i)
		if err := pub.Put(path, snap); err != nil {
			t.Fatalf("Put telemetry: %v", err)
		}
	}

	if err := pub.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	c := pub.Node().Container()
	skyPK := skycipher.PubKey(pk)
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		nonce = 1
	}
	r, err := c.LastRoot(skyPK, nonce)
	if err != nil {
		t.Fatalf("LastRoot: %v", err)
	}
	if r == nil || len(r.Refs) == 0 {
		t.Fatal("expected a non-empty Root after Flush")
	}
	return c, r, pk
}

// servingGetter serves objects from a container and records keys. An allow-set can limit it,
// returning errNotServed, to simulate a partial fill.
type servingGetter struct {
	src       *skyobject.Container
	allow     map[skycipher.SHA256]struct{} // nil => serve anything present
	requested []skycipher.SHA256
}

var errNotServed = errors.New("object not served (simulated missing telemetry)")

func (g *servingGetter) Get(key skycipher.SHA256) ([]byte, error) {
	g.requested = append(g.requested, key)
	if g.allow != nil {
		if _, ok := g.allow[key]; !ok {
			return nil, errNotServed
		}
	}
	if v, _, err := g.src.Get(key, 0); err == nil {
		return v, nil
	}
	// The registry body is not a plain CXDS object; serve the fixed
	// treestore registry by its reference.
	if key == skycipher.SHA256(treestore.Registry.Reference()) {
		return treestore.Registry.Encode(), nil
	}
	return nil, errNotServed
}

// TestTargetedFetchLandsFullListDespiteTelemetry checks the targeted path lands all
// transports even when only its own objects are served.
func TestTargetedFetchLandsFullListDespiteTelemetry(t *testing.T) {
	const nTransports = 200
	const nTelemetry = 200
	src, r, reporter := buildBigRoot(t, nTransports, nTelemetry)

	sink := &recordingSink{}
	a := &Aggregator{
		cxoNode:  newInMemNode(t),
		sink:     sink,
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}

	// Phase 1: full getter serves everything. The targeted walk fetches
	// only the objects it touches; record that set.
	full := &servingGetter{src: src}
	entries, version, ok := a.fetchDiscoveryLeafWithGetter(full, r)
	if !ok {
		t.Fatal("phase 1: targeted fetch did not land the tp-list leaf")
	}
	if version != "v-test" {
		t.Errorf("phase 1: version = %q, want v-test", version)
	}
	if len(entries) != nTransports {
		t.Fatalf("phase 1: reconciled %d transports, want all %d", len(entries), nTransports)
	}

	// The path is a handful of objects within budget, so it lands over a conn a full fill cannot.
	if len(full.requested) >= maxTargetedFetchObjects {
		t.Fatalf("phase 1: targeted fetch requested %d objects (>= budget %d) — not bounded to the path",
			len(full.requested), maxTargetedFetchObjects)
	}
	if len(full.requested) > nTelemetry {
		t.Fatalf("phase 1: targeted fetch requested %d objects — it is walking the telemetry subtree",
			len(full.requested))
	}

	// Phase 2 serves only the path's objects, so all telemetry errors. The list must still land.
	allow := make(map[skycipher.SHA256]struct{}, len(full.requested))
	for _, k := range full.requested {
		allow[k] = struct{}{}
	}
	restricted := &servingGetter{src: src, allow: allow}
	a2 := &Aggregator{
		cxoNode:  newInMemNode(t),
		sink:     sink,
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}
	entries2, _, ok2 := a2.fetchDiscoveryLeafWithGetter(restricted, r)
	if !ok2 {
		t.Fatal("phase 2: targeted fetch failed with telemetry withheld — it depends on the whole-Root fill")
	}
	if len(entries2) != nTransports {
		t.Fatalf("phase 2: reconciled %d transports with telemetry withheld, want all %d", len(entries2), nTransports)
	}

	// applyReconcile hands the full set to the sink declaratively.
	a.applyReconcile(entries, reporter, version)
	if len(sink.reconciles) != 1 {
		t.Fatalf("expected 1 ReconcileTransportsFromCXO call, got %d", len(sink.reconciles))
	}
	if got := len(sink.reconciles[0].entries); got != nTransports {
		t.Fatalf("sink reconcile received %d entries, want %d", got, nTransports)
	}
	if sink.reconciles[0].reporter != reporter {
		t.Fatalf("sink reconcile reporter = %v, want %v", sink.reconciles[0].reporter, reporter)
	}
}

// TestTargetedFetchMissingLeafCleanMiss checks a Root without tp-list returns ok=false, so
// the caller uses the cache, not an empty set.
func TestTargetedFetchMissingLeafCleanMiss(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	_ = pk
	pub, err := treestore.New(newInMemNode(t), sk, treestore.Config{BatchWindow: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("treestore.New: %v", err)
	}
	t.Cleanup(func() {
		if err := pub.Close(); err != nil {
			t.Logf("publisher close: %v", err)
		}
	})
	// Only telemetry, no tp-list leaf.
	if err := pub.Put("transports/deadbeef/current", []byte(`{"sent_bytes":1,"recv_bytes":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := pub.Flush(); err != nil {
		t.Fatal(err)
	}
	c := pub.Node().Container()
	skyPK := skycipher.PubKey(pk)
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		nonce = 1
	}
	r, err := c.LastRoot(skyPK, nonce)
	if err != nil {
		t.Fatal(err)
	}

	a := &Aggregator{
		cxoNode:  newInMemNode(t),
		sink:     &recordingSink{},
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}
	full := &servingGetter{src: c}
	if _, _, ok := a.fetchDiscoveryLeafWithGetter(full, r); ok {
		t.Fatal("expected ok=false for a Root without a tp-list leaf")
	}
}

// TestBoundedGetterBudget checks that every Get errors once the object count or deadline cap
// is exceeded.
func TestBoundedGetterBudget(t *testing.T) {
	// count cap
	served := 0
	inner := getterFunc(func(_ skycipher.SHA256) ([]byte, error) { served++; return []byte("x"), nil })
	bg := newBoundedGetter(inner, 3, time.Minute)
	for i := range 3 {
		if _, err := bg.Get(skycipher.SHA256{}); err != nil {
			t.Fatalf("get %d before cap should succeed: %v", i, err)
		}
	}
	if _, err := bg.Get(skycipher.SHA256{}); !errors.Is(err, errTargetedFetchBudget) {
		t.Fatalf("get past count cap: err = %v, want budget error", err)
	}

	// deadline cap
	bg2 := newBoundedGetter(inner, 1000, -1*time.Second) // already expired
	if _, err := bg2.Get(skycipher.SHA256{}); !errors.Is(err, errTargetedFetchBudget) {
		t.Fatalf("get past deadline: err = %v, want budget error", err)
	}
}

type getterFunc func(skycipher.SHA256) ([]byte, error)

func (f getterFunc) Get(key skycipher.SHA256) ([]byte, error) { return f(key) }

// walkAllObjects reads the whole Root tree through g, as a full fill would, and returns the
// count of distinct objects requested.
func walkAllObjects(t *testing.T, aggNode *node.Node, g *servingGetter, r *registry.Root) int {
	t.Helper()
	pack, err := aggNode.Container().Preview(r, g)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		t.Fatalf("root TreeNode: %v", err)
	}
	var walk func(n *treestore.TreeNode)
	walk = func(n *treestore.TreeNode) {
		count, err := n.Children.Len(pack)
		if err != nil {
			return
		}
		for i := range count {
			var entry treestore.TreeEntry
			if _, err := n.Children.ValueByIndex(pack, i, &entry); err != nil {
				continue
			}
			if entry.Sub.Hash != (skycipher.SHA256{}) {
				var sub treestore.TreeNode
				if err := entry.Sub.Value(pack, &sub); err == nil {
					walk(&sub)
				}
			}
		}
	}
	walk(&rootNode)
	distinct := make(map[skycipher.SHA256]struct{}, len(g.requested))
	for _, k := range g.requested {
		distinct[k] = struct{}{}
	}
	return len(distinct)
}

// TestDedicatedTPListFeedFillsCompletely checks a tp-list-only feed's object count does not
// grow with transports (skyenv.DmsgVisorTPListCXOPort).
func TestDedicatedTPListFeedFillsCompletely(t *testing.T) {
	const nTransports = 500

	// Dedicated feed: tp-list only, NO telemetry — the shape published on
	// DmsgVisorTPListCXOPort.
	dedSrc, dedRoot, _ := buildBigRoot(t, nTransports, 0)
	dedObjs := walkAllObjects(t, newInMemNode(t), &servingGetter{src: dedSrc}, dedRoot)

	// Combined feed: same tp-list PLUS a bulky telemetry tree — the shape on
	// DmsgCXOPort whose whole-Root fill breaks on a busy hub.
	combSrc, combRoot, _ := buildBigRoot(t, nTransports, 3000)
	combObjs := walkAllObjects(t, newInMemNode(t), &servingGetter{src: combSrc}, combRoot)

	t.Logf("Root object footprint at %d transports: dedicated tp-list feed = %d objects, combined telemetry feed (3000 leaves) = %d objects",
		nTransports, dedObjs, combObjs)

	// The dedicated Root stays a handful of objects, while the combined one adds one per
	// telemetry leaf.
	if dedObjs > maxTargetedFetchObjects {
		t.Fatalf("dedicated feed footprint = %d objects (> %d): not a one-round-trip fill",
			dedObjs, maxTargetedFetchObjects)
	}
	if combObjs <= dedObjs*10 {
		t.Fatalf("combined feed footprint = %d vs dedicated %d: expected the telemetry tree to dominate",
			combObjs, dedObjs)
	}

	// Serving only the dedicated tree's own objects still reconciles the full list.
	a := &Aggregator{
		cxoNode:  newInMemNode(t),
		sink:     &recordingSink{},
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}
	entries, version, ok := a.fetchDiscoveryLeafWithGetter(&servingGetter{src: dedSrc}, dedRoot)
	if !ok {
		t.Fatal("dedicated feed: discovery leaf did not land")
	}
	if version != "v-test" {
		t.Errorf("dedicated feed: version = %q, want v-test", version)
	}
	if len(entries) != nTransports {
		t.Fatalf("dedicated feed reconciled %d transports, want all %d", len(entries), nTransports)
	}
}

// TestFailedFetchReappliesCachedListWithoutDeleting checks a failed fetch refreshes the
// cached list and never reconciles it, as its absences may be newer transports.
func TestFailedFetchReappliesCachedListWithoutDeleting(t *testing.T) {
	sink := &recordingSink{}
	a := &Aggregator{
		sink:     sink,
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}
	var pub skycipher.PubKey
	pub[0] = 2
	reporter := cipher.PubKey(pub)
	a.lastList[pub] = cachedList{entries: []*transport.Entry{{ID: uuid.New()}}, version: "v-old"}

	a.reapplyCached(pub, reporter)
	if len(sink.reconciles) != 0 {
		t.Fatalf("cached re-apply went through the deleting reconcile %d time(s)", len(sink.reconciles))
	}
	if len(sink.refreshes) != 1 || sink.refreshes[0].version != "v-old" {
		t.Fatalf("expected one refresh of the cached list, got %+v", sink.refreshes)
	}

	var other skycipher.PubKey
	other[0] = 3
	a.reapplyCached(other, cipher.PubKey(other))
	if len(sink.refreshes) != 1 {
		t.Fatal("no cached list: nothing to re-apply")
	}
}

// A Root republishing an unchanged leaf reuses the decoded list; a changed
// leaf (another reporter's root here) is decoded afresh.
func TestTargetedFetchReusesUnchangedLeaf(t *testing.T) {
	src, r, _ := buildBigRoot(t, 20, 0)
	a := &Aggregator{
		cxoNode:  newInMemNode(t),
		sink:     &recordingSink{},
		log:      logging.MustGetLogger("test"),
		lastList: make(map[skycipher.PubKey]cachedList),
		fetching: make(map[skycipher.PubKey]struct{}),
	}
	first, _, ok := a.fetchDiscoveryLeafWithGetter(&servingGetter{src: src}, r)
	if !ok || len(first) != 20 {
		t.Fatalf("first fetch: ok=%v n=%d", ok, len(first))
	}
	again, _, ok := a.fetchDiscoveryLeafWithGetter(&servingGetter{src: src}, r)
	if !ok || len(again) != 20 || &again[0] != &first[0] {
		t.Fatalf("unchanged leaf was decoded again (ok=%v n=%d)", ok, len(again))
	}

	a.mu.Lock()
	c := a.lastList[r.Pub]
	c.sum++ // as if the cached list came from different bytes
	a.lastList[r.Pub] = c
	a.mu.Unlock()
	fresh, _, ok := a.fetchDiscoveryLeafWithGetter(&servingGetter{src: src}, r)
	if !ok || len(fresh) != 20 || &fresh[0] == &first[0] {
		t.Fatalf("changed leaf reused the cache (ok=%v n=%d)", ok, len(fresh))
	}
}
