package treestore

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// foldedFeedCfg is a group feed on disk: settled history folded, ten Roots kept.
var foldedFeedCfg = Config{BatchWindow: time.Millisecond, MemoryEntries: 2000, KeepRoots: 10}

// publishDays puts 40 messages over two days and heartbeats enough Roots that
// every kept Root shares the history, and returns the first day's hash.
func publishDays(t *testing.T, p *Publisher) skycipher.SHA256 {
	t.Helper()
	for i := range 40 {
		require.NoError(t, p.Put(foldTestPath(i), fmt.Appendf(nil, "v%d", i)))
	}
	require.NoError(t, p.Flush())
	for i := range 12 {
		require.NoError(t, p.Put("msgs/owner/heartbeat", fmt.Appendf(nil, "hb%d", i)))
		require.NoError(t, p.Flush())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	first := p.root.subs["msgs"].subs["sender"].subs["202601"].subs["01"]
	require.True(t, first.cached, "the history was published")
	return first.pubHash
}

func storeOpen(t *testing.T, dir string) *skyobject.Container {
	t.Helper()
	conf := skyobject.NewConfig()
	conf.DataDir = dir
	c, err := skyobject.NewContainer(conf)
	require.NoError(t, err)
	return c
}

// A killed visor loses the counts its cache held, and pruning old Roots then freed
// objects the newest Root used: members could not fill it, a folded owner froze (#157).
func TestPublisherSweep_RaisesCountsAKilledRunLeftLow(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dir := filepath.Join(t.TempDir(), "node")
	n := fileBackedNode(t, dir, sk)
	// A killed run also leaves the Roots it had not pruned yet, so the first
	// publish after the restart prunes many at once.
	backlog := foldedFeedCfg
	backlog.KeepRoots = 40
	p, err := New(n, sk, backlog)
	require.NoError(t, err)
	publishDays(t, p)
	for i := range 20 {
		require.NoError(t, p.Put("msgs/owner/heartbeat", fmt.Appendf(nil, "more%d", i)))
		require.NoError(t, p.Flush())
	}
	require.NoError(t, p.Close())
	require.NoError(t, n.Close())

	// What a kill leaves: every count the kept Roots added after an object was
	// first written is lost.
	c := storeOpen(t, dir)
	db := c.DB().CXDS()
	shared := map[skycipher.SHA256]uint32{}
	require.NoError(t, db.Iterate(func(k skycipher.SHA256, rc uint32, _ []byte) error {
		if rc > 1 {
			shared[k] = rc
		}
		return nil
	}))
	require.NotEmpty(t, shared, "the kept Roots share objects")
	for k, rc := range shared {
		_, err = db.Inc(k, 1-int(rc))
		require.NoError(t, err)
	}
	require.NoError(t, c.Close())

	conf := skyobject.NewConfig()
	conf.DataDir = dir
	sweepUnreachable(conf, nil)

	n = fileBackedNode(t, dir, sk)
	t.Cleanup(func() { _ = n.Close() }) //nolint:errcheck
	p, err = New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	for i := range 15 {
		require.NoError(t, p.Put("msgs/owner/heartbeat", fmt.Appendf(nil, "after%d", i)))
		require.NoError(t, p.Flush(), "publish %d after the restart", i)
		if i == 0 {
			p.runCleanup() // the backlog is pruned after the first publish
		}
	}
	p.runCleanup()
	require.True(t, rootWhole(n.Container(), p.lastRoot.Load()), "the published Root reaches only stored objects")
	got := walkAll(p)
	require.Equal(t, "v0", got[foldTestPath(0)])
	require.Equal(t, "v39", got[foldTestPath(39)])
	require.NoError(t, p.Close())
}

// A store that already lost a sub-tree, from a run before the fix, must not
// stop a folded owner for good. The rest is published again, whole.
func TestPublisherFold_RestartRepublishesARootWithHoles(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dir := filepath.Join(t.TempDir(), "node")
	n := fileBackedNode(t, dir, sk)
	p, err := New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	day := publishDays(t, p)
	require.NoError(t, p.Close())
	require.NoError(t, n.Close())

	c := storeOpen(t, dir)
	require.NoError(t, c.DB().CXDS().Del(day))
	require.NoError(t, c.Close())

	n = fileBackedNode(t, dir, sk)
	t.Cleanup(func() { _ = n.Close() }) //nolint:errcheck
	p, err = New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	require.NoError(t, p.Flush())
	require.True(t, rootWhole(n.Container(), p.lastRoot.Load()), "the Root with a hole is published again without it")

	require.NoError(t, p.Put(foldTestPath(40), []byte("after restart")))
	require.NoError(t, p.Flush(), "the owner still publishes")
	got := walkAll(p)
	require.Equal(t, "after restart", got[foldTestPath(40)])
	require.Equal(t, "v39", got[foldTestPath(39)], "the second day is kept")
	require.NotContains(t, got, foldTestPath(0), "the lost day is gone")
	require.NoError(t, p.Close())
}

// Whatever single object a store lost, a folded owner keeps publishing a whole Root.
// Members ignore a leaf that is gone, so what is lost here stays in their history.
func TestPublisherFold_RestartSurvivesAnyLostObject(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	base := t.TempDir()
	dir := filepath.Join(base, "node")
	n := fileBackedNode(t, dir, sk)
	p, err := New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	publishDays(t, p)
	last := p.lastRoot.Load()
	var objs []skycipher.SHA256
	seen := map[skycipher.SHA256]bool{last.Hash: true, skycipher.SHA256(last.Reg): true}
	require.NoError(t, n.Container().Walk(last, func(h skycipher.SHA256, _ int) (bool, error) {
		if seen[h] || h == (skycipher.SHA256{}) {
			return false, nil
		}
		seen[h] = true
		if h != last.Refs[0].Hash { // without the root level nothing is left to open
			objs = append(objs, h)
		}
		return true, nil
	}))
	require.NoError(t, p.Close())
	require.NoError(t, n.Close())
	require.Greater(t, len(objs), 20)

	for i := 0; i < len(objs); i += len(objs) / 12 {
		lost := objs[i]
		t.Run(lost.Hex()[:8], func(t *testing.T) {
			caseDir := filepath.Join(base, lost.Hex()[:8])
			require.NoError(t, os.CopyFS(caseDir, os.DirFS(dir)))
			c := storeOpen(t, caseDir)
			require.NoError(t, c.DB().CXDS().Del(lost))
			require.NoError(t, c.Close())

			n := fileBackedNode(t, caseDir, sk)
			defer n.Close() //nolint:errcheck
			p, err := New(n, sk, foldedFeedCfg)
			require.NoError(t, err)
			defer p.Close() //nolint:errcheck
			require.NoError(t, p.Put(foldTestPath(40), []byte("after")))
			require.NoError(t, p.Flush(), "the owner still publishes")
			require.True(t, rootWhole(n.Container(), p.lastRoot.Load()), "the published Root reaches only stored objects")
			require.Equal(t, "after", walkAll(p)[foldTestPath(40)])
		})
	}
}

// A level that lost one entry keeps the others. The read used to stop at the
// first missing entry and the publisher came up empty (seen on two phones).
func TestPublisherFold_RestartKeepsALevelWithALostEntry(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dir := filepath.Join(t.TempDir(), "node")
	n := fileBackedNode(t, dir, sk)
	p, err := New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	publishDays(t, p)
	p.mu.Lock()
	month := p.root.subs["msgs"].subs["sender"].subs["202601"].pubHash
	p.mu.Unlock()
	up, err := n.Container().Unpack(skycipher.SecKey(sk), Registry)
	require.NoError(t, err)
	var node TreeNode
	require.NoError(t, (&registry.Ref{Hash: month}).Value(up, &node))
	var firstDay skycipher.SHA256
	require.NoError(t, node.Children.Ascend(up, func(_ int, h skycipher.SHA256) error {
		var entry TreeEntry
		val, err := up.Get(h)
		require.NoError(t, err)
		_, err = encoder.DeserializeRaw(val, &entry)
		require.NoError(t, err)
		if entry.Name == "01" {
			firstDay = h
		}
		return nil
	}))
	require.NoError(t, up.Close())
	require.NotEqual(t, skycipher.SHA256{}, firstDay)
	require.NoError(t, p.Close())
	require.NoError(t, n.Close())

	c := storeOpen(t, dir)
	require.NoError(t, c.DB().CXDS().Del(firstDay))
	require.NoError(t, c.Close())

	n = fileBackedNode(t, dir, sk)
	t.Cleanup(func() { _ = n.Close() }) //nolint:errcheck
	p, err = New(n, sk, foldedFeedCfg)
	require.NoError(t, err)
	require.NoError(t, p.Put(foldTestPath(40), []byte("after")))
	require.NoError(t, p.Flush())
	require.True(t, rootWhole(n.Container(), p.lastRoot.Load()))
	got := walkAll(p)
	require.Equal(t, "v39", got[foldTestPath(39)], "the second day is kept")
	require.NotContains(t, got, foldTestPath(0))
	require.NoError(t, p.Close())
}
