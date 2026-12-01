// Package skyobject pkg/cxo/skyobject/container.go c2-net-cxo
package skyobject

import (
	"log"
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

	// human readable (used by node for debugging)
	cxPath, idxPath string
}

// HumanCXDSPath returns human readable path
// to CXDS. It used by the node package for
// dbug logs
func (c *Container) HumanCXDSPath() string {
	return c.cxPath
}

// HumanIdxDBPath returns human readable path
// to IdxDB. It used by the node package for
// dbug logs
func (c *Container) HumanIdxDBPath() string {
	return c.idxPath
}

// NewContainer creates Container instance using provided
// Config. If the Config is nil, then default config is
// used (see NewConfig function)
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

	// Only create the on-disk data dir when there IS an on-disk DB. In InMemoryDB
	// mode the DataDir is unused (the CXDS/IdxDB live in memory), and creating it
	// is not just wasteful — it's fatal under js/wasm, where the default DataDir
	// resolves to /tmp and mkdir is "not implemented on js". Guarding this lets a
	// wasm visor run an in-memory CXO publisher.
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

func (c *Container) getHashRCs() (cr *cxdsRCs, err error) { //nolint:unused
	cr = new(cxdsRCs)
	cr.hr = make(map[cipher.SHA256]rcs)

	err = c.db.CXDS().Iterate(
		func(hash cipher.SHA256, rc uint32, val []byte) (err error) {

			cr.amount++                   // stat
			cr.volume += uint32(len(val)) //nolint:gosec // stat

			cr.hr[hash] = rcs{rc: rc}
			return
		})

	if err != nil {
		return
	}

	return
}

func (c *Container) getPack(reg *registry.Registry) (pack *Pack) {
	pack = new(Pack)

	pack.deg = c.conf.Degree
	pack.reg = reg
	pack.c = c

	return
}

func (c *Container) initRoot(cr *cxdsRCs, rootHash cipher.SHA256) (err error) { //nolint:unused

	var val []byte
	if val, _, err = c.Get(rootHash, 0); err != nil {
		return err
	}

	var r *registry.Root
	if r, err = registry.DecodeRoot(val); err != nil {
		return err
	}

	if val, _, err = c.Get(cipher.SHA256(r.Reg), 0); err != nil {
		return err
	}

	var reg *registry.Registry
	if reg, err = registry.DecodeRegistry(val); err != nil {
		return err
	}

	var pack = c.getPack(reg)

	err = r.Walk(pack,
		func(
			hash cipher.SHA256,
			_ int,
		) (
			deepper bool,
			err error,
		) {

			var rc, ok = cr.hr[hash]
			if ok == false { //nolint:staticcheck
				err = data.ErrNotFound
				return
			}
			rc.cc++
			deepper = rc.cc == 1 // go deepper for first look
			cr.hr[hash] = rc
			return

		})

	return err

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

// Walk walks throug given Root calling given
// walkFunc for every object of the Root including
// hash of the Root and Registry (depending on the
// deepper reply of the WalkFunc).
//
// The Walk obtains objects of the Root from DB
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

	// Latent nil-deref companion to Index.LastRoot's panic site:
	// DecodeRoot returns (nil, err) on a malformed payload, and the
	// pre-fix `r.Hash = hash` on the next line panicked with
	// "invalid memory address or nil pointer dereference". Couldn't
	// fire when CXDS retention was broken (every byte ever Set was
	// still resolvable, so DecodeRoot was being fed valid input);
	// post-#2676 the bytes can actually be missing, and any path
	// that lands on a stale-but-truncated payload would crash here.
	if r, err = registry.DecodeRoot(val); err != nil {
		return
	}
	r.Hash = hash
	return
}

// RootByHash returns Root by its hash, that is
// obvious. Errors the method can returns are
// data.ErrNotfound or decoding error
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

// Close the Container and related DB. The DB
// will be closed, even if the Container created
// with user-provided DB.
func (c *Container) Close() (err error) {

	// Stop the embedded Index's indexStat.secondLoop goroutine first.
	// Container defines its own Close, which shadows the embedded
	// Index.Close — so without this call it never runs and every Container
	// teardown leaks one secondLoop goroutine (proven: N close cycles leak
	// N goroutines). i.stat.Close runs before any Index.Close error, so the
	// goroutine is reaped regardless of the best-effort return.
	_ = c.Index.Close() //nolint:errcheck,gosec

	// the Cache.Close closes CXDS
	if err = c.Cache.Close(); err == nil {
		err = c.db.Close() //nolint:errcheck,gosec
	} else {
		c.db.Close() //nolint:errcheck,gosec // ignore error
	}

	return

}

func fatal(args ...any) {
	log.Fatalln(args...)
}

func fatalf(format string, args ...any) { //nolint:unused
	log.Fatalf(format, args...)
}
