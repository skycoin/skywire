// Package skyobject pkg/cxo/skyobject/container.go c2-net-cxo
package skyobject

import (
	"path/filepath"
	"sync"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/data/cxds"
	"github.com/skycoin/skywire/pkg/cxo/data/idxdb"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A Container represents
type Container struct {
	Cache // cache of the Container
	Index // memory mapped IdxDB

	db *data.DB // database

	conf *Config // configurations

	deltas deltaStore // objects new per Root, see RecordDelta

	fillVerifyMx sync.Mutex
	fillVerify   map[cipher.PubKey]struct{} // feeds to fill in full, see FillVerifyMark

	fillSkipMx sync.Mutex
	fillSkip   map[cipher.PubKey]FillSkip // subtrees not to fetch, see FillSkipSet

	// human readable (used by node for debugging)
	cxPath, idxPath string
}

// HumanCXDSPath returns a readable CXDS path for the node's debug logs.
func (c *Container) HumanCXDSPath() string {
	return c.cxPath
}

// HumanIdxDBPath returns a readable IdxDB path for the node's debug logs.
func (c *Container) HumanIdxDBPath() string {
	return c.idxPath
}

// NewContainer creates a Container from conf, or the defaults if nil (see NewConfig).
func NewContainer(conf *Config) (c *Container, err error) {

	if conf == nil {
		conf = NewConfig() // default
	}

	c = new(Container)

	c.conf = conf // keep

	if err = c.createDB(conf); err != nil {
		return c, err
	}

	defer func() {
		if err != nil {
			c.db.Close()         //nolint:errcheck,gosec // ignore error
			c.Cache.stat.Close() // release resources
		}
	}()

	// check size of objects
	if err = c.checkSize(); err != nil {
		return c, err
	}

	// initialize cache
	c.initCache()

	if err = c.Index.load(c); err != nil {
		return c, err
	}

	return c, err // done
}

func (c *Container) createDB(conf *Config) (err error) {

	// Create DataDir only for an on-disk DB. On js/wasm mkdir is not implemented, so an
	// in-memory publisher would fail.
	if conf.DataDir != "" && !conf.InMemoryDB {
		if err = mkdirp(conf.DataDir); err != nil {
			return err
		}
	}

	var db *data.DB

	if conf.DB != nil {

		c.cxPath, c.idxPath = "<used provided DB>", "<used provided DB>"
		db = conf.DB

	} else if conf.InMemoryDB == true { //nolint:staticcheck

		c.cxPath, c.idxPath = "<in memory>", "<in memory>"
		db = data.NewDB(cxds.NewMemoryCXDS(), idxdb.NewMemeoryDB())

	} else {

		if conf.DBPath == "" {
			c.cxPath = filepath.Join(conf.DataDir, CXDS)
			c.idxPath = filepath.Join(conf.DataDir, IdxDB)
		} else {
			c.cxPath = conf.DBPath + ".cxds"
			c.idxPath = conf.DBPath + ".idx"
		}

		var cx data.CXDS
		var idx data.IdxDB

		cxOpts := cxds.DriveOptions{NoSync: conf.NoSyncCXDS}
		idxOpts := idxdb.DriveOptions{NoSync: conf.NoSyncCXDS}

		if cx, err = cxds.NewDriveCXDSWithOptions(c.cxPath, cxOpts); err != nil {
			return err
		}

		if idx, err = idxdb.NewDriveIdxDBWithOptions(c.idxPath, idxOpts); err != nil {
			cx.Close() //nolint:errcheck,gosec
			return err
		}

		db = data.NewDB(cx, idx)

	}

	c.db = db

	return err
}

type rcs struct { //nolint:unused
	rc uint32 // saved rc (DB)
	cc uint32 // correct rc (determined by walking)
}

type cxdsRCs struct { //nolint:unused
	hr map[cipher.SHA256]rcs // hash -> {rc, actual rc}

	amount uint32 // stat
	volume uint32 // stat
}

func (c *Container) getPack(reg *registry.Registry) (pack *Pack) {
	pack = new(Pack)

	pack.deg = c.conf.Degree
	pack.reg = reg
	pack.c = c

	return
}

func (c *Container) checkSize() (err error) {

	if c.conf.CheckSizes == false { //nolint:staticcheck
		return
	}

	err = c.db.CXDS().Iterate(
		func(key cipher.SHA256, _ uint32, _ []byte) (err error) {
			var val []byte
			if val, _, err = c.db.CXDS().Get(key, 0); err != nil {
				return
			}
			if len(val) > c.conf.MaxObjectSize {
				return &ObjectIsTooLargeError{key}
			}
			return
		})

	return

}

// DB of the Container.
func (c *Container) DB() (db *data.DB) {
	return c.db
}

// Walk calls walkFunc for the objects of a Root, from the DB, including the Root and
// Registry hashes, as deep as walkFunc asks.
func (c *Container) Walk(
	r *registry.Root,
	walkFunc registry.WalkFunc,
) (
	err error,
) {

	var reg *registry.Registry
	if reg, err = c.Registry(r.Reg); err != nil {
		return
	}

	var pack = c.getPack(reg)

	return c.walkRoot(pack, r, walkFunc)
}

func (c *Container) walkRoot(
	pack registry.Pack,
	r *registry.Root,
	walkFunc registry.WalkFunc,
) (
	err error,
) {

	defer func() {
		if err == registry.ErrStopIteration {
			err = nil
		}
	}()

	// hash of the Root is first (ignore deepper)
	if _, err = walkFunc(r.Hash, 0); err != nil {
		return
	}

	// registry is second (ignore deepper)
	if _, err = walkFunc(cipher.SHA256(r.Reg), 0); err != nil {
		return
	}

	return r.Walk(pack, walkFunc)
}

// Config returns configs of the Container.
// The Config must not be modified
func (c *Container) Config() (conf *Config) {
	return c.conf
}

func (c *Container) rootByHash(
	hash cipher.SHA256,
) (
	r *registry.Root,
	err error,
) {
	var val []byte
	if val, _, err = c.Get(hash, 0); err != nil {
		return
	}

	// Return on error, since DecodeRoot gives a nil r and the bytes can be missing or
	// truncated (#2676).
	if r, err = registry.DecodeRoot(val); err != nil {
		return
	}
	r.Hash = hash
	return
}

// RootByHash returns a Root by hash, or data.ErrNotFound or a decoding error.
func (c *Container) RootByHash(
	hash cipher.SHA256,
) (
	r *registry.Root,
	err error,
) {

	if r, err = c.rootByHash(hash); err != nil {
		return
	}

	// signature

	var dr *data.Root
	if dr, err = c.dataRoot(r.Pub, r.Nonce, r.Seq); err != nil {
		return
	}

	r.Sig = dr.Sig
	r.Full = true
	return
}

// Close closes the Container and its DB, even a user-provided one.
func (c *Container) Close() (err error) {

	// Container.Close shadows Index.Close, so call it here or its secondLoop goroutine leaks.
	_ = c.Index.Close() //nolint:errcheck,gosec

	// the Cache.Close closes CXDS
	if err = c.Cache.Close(); err == nil {
		err = c.db.Close() //nolint:errcheck,gosec
	} else {
		c.db.Close() //nolint:errcheck,gosec // ignore error
	}

	return

}
