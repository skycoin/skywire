// Package skyobject pkg/cxo/skyobject/cache_count_test.go c2-net-cxo
package skyobject

import (
	"errors"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

func countsTestContainer(t *testing.T) (*Container, cipher.SHA256, func() int) {
	t.Helper()
	conf := getTestConfig()
	conf.CacheMaxItemSize = 8
	c, err := NewContainer(conf)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck
	val := []byte("a value that the cache does not take")
	key := cipher.SumSHA256(val)
	_, err = c.Set(key, val, 1)
	require.NoError(t, err)
	return c, key, func() int {
		_, rc, err := c.DB().CXDS().Get(key, 0)
		require.NoError(t, err)
		return int(rc)
	}
}

// A Root that uses a large object which is already stored counts it once when it
// is filled, and not at all when it is not.
func TestLargeObjectCountOfAFill(t *testing.T) {
	c, key, count := countsTestContainer(t)
	want := func() {
		got := make(chan Object, 1)
		require.NoError(t, c.Want(key, got, 1))
		require.Equal(t, 1, (<-got).RC)
	}
	want()
	require.NoError(t, c.Finc(key, -1))
	require.Equal(t, 1, count())
	want()
	require.NoError(t, c.Finc(key, 1))
	require.Equal(t, 2, count())
}

// A rejected fill leaves no cache entry without a value behind.
func TestRejectedLargeObjectLeavesTheCache(t *testing.T) {
	c, key, _ := countsTestContainer(t)
	c.Cache.mx.Lock()
	c.is[key] = &item{fc: 1}
	c.Cache.mx.Unlock()
	require.NoError(t, c.Finc(key, -1))
	require.False(t, c.Cached(key))
}

func TestRegistryCacheDropsTheOldest(t *testing.T) {
	conf := getTestConfig()
	conf.CacheRegistries = 2
	c, err := NewContainer(conf)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	var refs []registry.RegistryRef
	c.Cache.mx.Lock()
	defer c.Cache.mx.Unlock()
	for i, name := range []string{"test.A", "test.B", "test.C"} {
		r := registry.NewRegistry(func(r *registry.Reg) { r.Register(name, User{}) })
		c.addRegistryToCache(r)
		c.rs[r.Reference()].cachePoints = cachePoints(i + 1)
		refs = append(refs, r.Reference())
	}
	require.NotContains(t, c.rs, refs[0])
	require.Contains(t, c.rs, refs[1])
}

// An older Root that arrives late does not become the last one of its head.
func TestOlderRootDoesNotReplaceTheLast(t *testing.T) {
	c := getTestContainer()
	defer c.Close() //nolint:errcheck
	pk, _ := cipher.GenerateKeyPair()
	require.NoError(t, c.AddFeed(pk))
	for _, seq := range []uint64{5, 3} {
		r := &registry.Root{Pub: pk, Nonce: 1, Seq: seq, Full: true, Time: int64(seq)} //nolint:gosec
		r.Hash = cipher.SumSHA256([]byte{byte(seq)})                                   //nolint:gosec
		r.Prev = cipher.SumSHA256([]byte{byte(seq - 1)})                               //nolint:gosec
		r.Sig = cipher.Sig{1}
		_, err := c.AddRoot(r)
		require.NoError(t, err)
	}
	last, err := c.LastRootSeq(pk, 1)
	require.NoError(t, err)
	require.EqualValues(t, 5, last)
}

// A publish that is rolled back and tried again counts its objects once.
func TestRetryAfterARollbackCountsOnce(t *testing.T) {
	t.Run("memory", func(t *testing.T) { retryAfterRollback(t, getTestConfig()) })
	t.Run("disk", func(t *testing.T) {
		conf := NewConfig()
		conf.DataDir = t.TempDir()
		retryAfterRollback(t, conf)
	})
}

func retryAfterRollback(t *testing.T, conf *Config) {
	t.Helper()
	c, err := NewContainer(conf)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	pk, sk := cipher.GenerateKeyPair()
	require.NoError(t, c.AddFeed(pk))
	up, err := c.Unpack(sk, testRegistry)
	require.NoError(t, err)
	var hash cipher.SHA256
	attempt := func(end error) error {
		return c.WithBatch(func() error {
			d := createDynamic(up, testRegistry, "test.User", &User{Name: "Alice"})
			hash = d.Hash
			if end != nil {
				return end
			}
			return c.Save(up, &registry.Root{Pub: pk, Nonce: 1, Refs: []registry.Dynamic{d}})
		})
	}
	require.Error(t, attempt(errors.New("rolled back")))
	require.NoError(t, attempt(nil))
	require.NoError(t, up.Close())
	rc, err := c.Inc(hash, 0)
	require.NoError(t, err)
	require.Equal(t, 1, rc)
}

// Close gives back what a Save counted when its Root could not be indexed.
func TestCloseAfterAnUnindexedRoot(t *testing.T) {
	c := getTestContainer()
	defer c.Close() //nolint:errcheck
	pk, sk := cipher.GenerateKeyPair()
	require.NoError(t, c.AddFeed(pk))
	up, err := c.Unpack(sk, testRegistry)
	require.NoError(t, err)
	d := createDynamic(up, testRegistry, "test.User", &User{Name: "Alice"})
	require.Error(t, c.WithBatch(func() error {
		if err := c.Save(up, &registry.Root{Pub: pk, Nonce: 1, Refs: []registry.Dynamic{d}}); err != nil {
			return err
		}
		return c.DelFeed(pk)
	}))
	require.NoError(t, up.Close())
	rc, err := c.Inc(d.Hash, 0)
	require.NoError(t, err)
	require.Zero(t, rc)
}
