// Package skyobject pkg/cxo/skyobject/cache.go c2-net-cxo
package skyobject

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A CachePolicy represents cache policy
// that is obvious
type CachePolicy int

// cache policies
const (
	LRU CachePolicy = iota // LRU cache
	LFU                    // LFU cache
)

// String implements fmt.Stringer interface
func (c CachePolicy) String() string {
	switch c {
	case LRU:
		return "LRU"
	case LFU:
		return "LFU"
	}
	return fmt.Sprintf("CachePolicy<%d>", c)
}

// Object is a DB object with its bytes, hash and reference count.
type Object struct {
	Key cipher.SHA256 // hash of the Val
	Val []byte        // vlaue
	RC  int           // references count (hard)
	Err error         // max object size error
}

// points that depend on policy
type cachePoints int

// touch the points
func (c *cachePoints) touch(policy CachePolicy) {

	switch policy {
	case LRU:
		*c = cachePoints(time.Now().Unix()) // last access
	case LFU:
		*c++ // access
	default:
		panic("cache with undefined CachePolicy: " + policy.String())
	}

}

type item struct {
	// chan -> inc
	fwant map[chan<- Object]int // wanters

	// Points are a Unix time or an access count (LRU or LFU), depending on the cache policy.
	cachePoints

	// hard rc = cc -fc
	// sync rc = cc - rc

	// if cc is 0, then item removed (even if fc > 0);
	// but in this case (fc > 0)

	fc  int    // fillers incs
	cc  int    // cached rc
	rc  int    // db incs
	val []byte // value
}

func (i *item) isWanted() (ok bool) {
	return len(i.fwant) > 0
}

func (i *item) isFilling() (ok bool) {
	return len(i.val) == 0
}

// itemRegistry
type itemRegistry struct {
	r           *registry.Registry // the Registry
	cachePoints                    // LRU or LFU points
}

// A Cache is internal and used by Container.
// The Cache can't be created and used outside
type Cache struct {
	mx sync.Mutex

	c      *Container // back reference
	enable bool       //

	amount int // number of items in the Cache
	volume int // volume of items in the Cache

	amountc int // clean down to this (const)
	volumec int // clean down to this (const)

	is map[cipher.SHA256]*item
	rs map[registry.RegistryRef]*itemRegistry

	rankBuf []rankItem // scratch for cleanDown, under mx

	stat *cxdsStat

	closeo sync.Once //nolint:unused

	// batchTx redirects db() to the WithBatch tx. Every c.mx holder during the tx must see
	// it, or it blocks on bbolt's writer lock while the tx owner waits on c.mx.
	batchTx atomic.Pointer[data.CXDS]

	// batchRec holds keys written in the active WithBatch, evicted from c.is on rollback so
	// that cached values stay in the store. Guarded by c.mx.
	batchRec map[cipher.SHA256]struct{}

	// batchCommitted holds what batchAfterCommit deferred to the commit of
	// the active WithBatch. Guarded by c.mx like batchRec.
	batchCommitted []func() error
	batchUndone    []func() // run, under mx, when the batch is rolled back

	// batchMu allows one WithBatch at a time, since two would deadlock on c.mx and the
	// writer.
	batchMu sync.Mutex
}

// initialize the Cache
func (c *Container) initCache() {

	c.Cache.c = c // back reference

	c.Cache.enable = !(c.conf.CacheMaxAmount == 0 || c.conf.CacheMaxVolume == 0)

	c.Cache.amountc = int(
		float64(c.conf.CacheMaxAmount) * (1.0 - c.conf.CacheCleaning),
	)
	c.Cache.volumec = int(
		float64(c.conf.CacheMaxVolume) * (1.0 - c.conf.CacheCleaning),
	)

	c.Cache.amount = 0 // cache amount
	c.Cache.volume = 0 // cache volume

	c.Cache.is = make(map[cipher.SHA256]*item, c.conf.CacheMaxAmount)
	c.Cache.rs = make(map[registry.RegistryRef]*itemRegistry,
		c.conf.CacheRegistries)

	c.Cache.stat = newCxdsStat(c.conf.RollAvgSamples, c.conf.TrackRollingAverages)
}

func (c *Cache) amountVolume() (a, v int) {
	c.mx.Lock()
	defer c.mx.Unlock()

	return c.amount, c.volume
}

// reset the Cache
func (c *Cache) reset() { //nolint:unused
	c.is = nil
	c.rs = nil
	c.stat.Close() //nolint:errcheck,gosec
	c.stat = nil
}

// db returns the pinned batch CXDS if any, else the store. Call it while holding c.mx.
func (c *Cache) db() data.CXDS {
	if tx := c.batchTx.Load(); tx != nil {
		return *tx
	}
	return c.c.db.CXDS()
}

// WithBatch runs fn's Cache ops in one tx. Lock order is c.mx then the writer, so hold
// c.mx around opening and unpinning it, not across fn. Not reentrant.
func (c *Cache) WithBatch(fn func() error) error {
	c.batchMu.Lock()
	defer c.batchMu.Unlock()
	committed, err := c.withBatchTx(fn)
	if err != nil {
		return err
	}
	for _, hook := range committed {
		if err := hook(); err != nil {
			return err
		}
	}
	return nil
}

// withBatchTx is WithBatch without its lock, and returns the hooks fn left
// for batchAfterCommit once the tx committed.
func (c *Cache) withBatchTx(fn func() error) (committed []func() error, err error) {
	// Take c.mx before the writer. fn runs on this goroutine, so the bool needs no sync.
	c.mx.Lock()
	held := true
	unlock := func() {
		if held {
			held = false
			c.mx.Unlock()
		}
	}
	// Covers step (3)'s re-lock, and the case where RunBatch fails
	// before ever calling us back.
	defer unlock()

	// Track value writes so a rollback can undo them in c.is (see batchRec).
	c.batchRec = make(map[cipher.SHA256]struct{})

	store := c.c.db.CXDS()
	kept := false // the in-memory store hands out itself and keeps its writes
	err = store.RunBatch(func(scoped data.CXDS) (err error) {
		kept = scoped == store
		c.batchTx.Store(&scoped)
		c.batchCommitted = nil
		// (2) The pin is visible to everyone who takes c.mx from here
		// on; hand the Cache back to them.
		unlock()
		defer func() {
			// (3) Drain in-flight scoped users, then retire the pin.
			c.mx.Lock()
			held = true
			c.batchTx.Store(nil)
			// On rollback evict the written keys from c.is, so a later Set persists them again
			// instead of hitting the cache and freezing the publisher.
			if err == nil {
				committed = c.batchCommitted
			}
			c.batchCommitted = nil
		}()
		err = fn()
		return err
	})
	// c.mx is held here. The commit itself can fail too.
	if err != nil {
		c.dropBatchWrites()
		committed = nil
		for _, undone := range c.batchUndone {
			if !kept {
				undone()
			}
		}
	}
	c.batchRec, c.batchUndone = nil, nil
	return committed, err
}

// batchAfterCommit runs fn once the open batch has committed, or now when no
// batch is open, so an index write lands only after the objects it names.
func (c *Cache) batchAfterCommit(fn func() error) error {
	c.mx.Lock()
	if c.batchTx.Load() != nil {
		c.batchCommitted = append(c.batchCommitted, fn)
		c.mx.Unlock()
		return nil
	}
	c.mx.Unlock()
	return fn()
}

// batchAfterRollback runs fn, under c.mx, when the open batch tx is rolled back.
func (c *Cache) batchAfterRollback(fn func()) {
	c.mx.Lock()
	defer c.mx.Unlock()
	if c.batchTx.Load() != nil {
		c.batchUndone = append(c.batchUndone, fn)
	}
}

// recordBatchWrite notes a value written to the batch tx, so rollback can evict it.
// It is a no-op outside a batch. Call with c.mx held.
func (c *Cache) recordBatchWrite(key cipher.SHA256) {
	if c.batchRec != nil {
		c.batchRec[key] = struct{}{}
	}
}

// dropBatchWrites evicts the entries written by a rolled-back WithBatch, without db().Inc.
// Otherwise a later Set would not re-persist them. Call with c.mx held.
func (c *Cache) dropBatchWrites() {
	for key := range c.batchRec {
		it, ok := c.is[key]
		if !ok {
			continue
		}
		c.amount--
		c.volume -= len(it.val)
		delete(c.is, key)
	}
}

// call it under lock
func (c *Cache) addRegistryToCache(r *registry.Registry) {

	// if it already exists

	if ir, ok := c.rs[r.Reference()]; ok == true { //nolint:staticcheck
		ir.touch(c.c.conf.CachePolicy)
		return
	}

	// clean if need

	if len(c.rs) == c.c.conf.CacheRegistries {

		var (
			tormr registry.RegistryRef // reference
			tormp cachePoints          // points
		)

		for rr, ir := range c.rs {
			if tormr == (registry.RegistryRef{}) || ir.cachePoints < tormp {
				tormr = rr
				tormp = ir.cachePoints
			}
		}

		delete(c.rs, tormr)

	}

	// add

	var ir = &itemRegistry{r: r}

	ir.touch(c.c.conf.CachePolicy)
	c.rs[r.Reference()] = ir
}

// AddRegistryToCache adds given registry to Cache
func (c *Cache) AddRegistryToCache(r *registry.Registry) {

	if c.c.conf.CacheRegistries <= 0 {
		return
	}

	c.mx.Lock()
	defer c.mx.Unlock()

	c.addRegistryToCache(r)

}

// Registry returns the Registry from the Cache, or loads it from the DB and caches it.
func (c *Cache) Registry(
	rr registry.RegistryRef, // : the reference
) (
	r *registry.Registry, //    : registry
	err error, //               : an error
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	// check out cache first

	if ir, ok := c.rs[rr]; ok == true { //nolint:staticcheck
		r = ir.r
		ir.touch(c.c.conf.CachePolicy)
		return r, err
	}

	// get from DB and add to cache after

	var val []byte
	if val, _, err = c.get(cipher.SHA256(rr), 0); err != nil {
		return r, err
	}

	if r, err = registry.DecodeRegistry(val); err != nil {
		return r, err
	}

	if c.c.conf.CacheRegistries >= 0 {
		c.addRegistryToCache(r)
	}

	return r, err
}

// Clsoe the Cache returning DB error
// or nil
func (c *Cache) Close() (err error) {

	c.mx.Lock()
	defer c.mx.Unlock()

	// sync items
	for key, it := range c.is {

		// make wanted items filling
		if it.isWanted() == true { //nolint:staticcheck
			for _, winc := range it.fwant {
				it.fc += winc
			}
			it.fwant = nil
		}

		it.cc -= it.fc // remove all fincs
		it.fc = 0

		// One count that cannot be written must not lose the others.
		if derr := c.delete(key, it); derr != nil {
			err = errors.Join(err, derr)
		}

	}

	// close the CXDS
	err = errors.Join(err, c.c.db.CXDS().Close())
	c.stat.Close() // close goroutine

	return err
}

// delete item from the Cache
func (c *Cache) delete(key cipher.SHA256, it *item) (err error) {

	var inc = it.cc - it.rc // real rc

	if inc != 0 {

		_, err = c.db().Inc(key, inc)
		c.stat.addWritingDBRequest() // write DB

		if err != nil {
			return err
		}

	}

	c.amount--
	c.volume -= len(it.val)

	if it.fc == 0 {
		delete(c.is, key)
		return err
	}

	// keep the item if the fc is not zero,
	// just make it filling

	it.val = nil
	it.rc = 0
	it.cc = 0
	it.cachePoints = 0

	return err
}

type rankItem struct {
	key cipher.SHA256
	it  *item
}

// clean the Cache down to lower boundary
func (c *Cache) cleanDown(vol int) (err error) {

	// stat (average cleaning time)
	var tp = time.Now()
	defer func() { c.stat.addCacheCleaning(time.Now().Sub(tp)) }() //nolint:staticcheck

	// A value slice reused on the Cache avoids allocating per entry. cleanDown holds the
	// Cache lock.
	var rank = c.rankBuf[:0]
	if cap(rank) < len(c.is) {
		rank = make([]rankItem, 0, len(c.is)+len(c.is)/4)
	}
	buf := rank
	defer func() {
		clear(buf[:cap(buf)])
		c.rankBuf = buf[:0]
	}()

	for key, it := range c.is {

		if it.isWanted() == true { //nolint:staticcheck
			continue // skip wanted
		}

		if it.isFilling() == true { //nolint:staticcheck
			continue // skip filling (where val is nil)
		}

		rank = append(rank, rankItem{key, it})

	}

	// sort the rank using cachePoints; we
	// are removing items with less points

	slices.SortFunc(rank, func(a, b rankItem) int {
		return cmp.Compare(a.it.cachePoints, b.it.cachePoints)
	})

	// Pick all victims first, then evict together, so pending rc changes are not written one
	// slow batched Inc at a time under c.mx.
	var (
		amount = c.amount
		volume = c.volume
		i      int // rank[:i] are the victims
	)

	// clean by amount first

	if amount+1 > c.c.conf.CacheMaxAmount {
		for ; i < len(rank); i++ {
			if amount < c.amountc { // actually, `amount + 1 == ...`
				break
			}
			amount--
			volume -= len(rank[i].it.val)
		}
	}

	// clean by volume if need

	if volume+vol >= c.c.conf.CacheMaxVolume {
		for ; i < len(rank); i++ {
			if volume+vol <= c.volumec {
				break
			}
			volume -= len(rank[i].it.val)
		}
	}

	return c.deleteMany(rank[:i])
}

// deleteMany evicts items, writing their pending rc changes to the store in
// one transaction.
func (c *Cache) deleteMany(victims []rankItem) error {
	pending := false
	for _, ri := range victims {
		if ri.it.cc != ri.it.rc {
			pending = true
			break
		}
	}
	if pending {
		err := c.db().RunBatch(func(db data.CXDS) error {
			for _, ri := range victims {
				if inc := ri.it.cc - ri.it.rc; inc != 0 {
					if _, err := db.Inc(ri.key, inc); err != nil {
						return err
					}
					c.stat.addWritingDBRequest()
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, ri := range victims {
			ri.it.rc = ri.it.cc // written above, so delete has nothing left to write
		}
	}
	for _, ri := range victims {
		if err := c.delete(ri.key, ri.it); err != nil {
			return err
		}
	}
	return nil
}

// create regular item in the cache
func (c *Cache) putItem(
	key cipher.SHA256,
	val []byte,
	rc int,
) (
	err error,
) {

	if c.enable == false { //nolint:staticcheck
		return err
	}

	if len(val) > c.c.conf.CacheMaxItemSize {
		return err
	}

	if rc == 0 {
		return err // don't cache stale values
	}

	switch {
	case c.amount+1 > c.c.conf.CacheMaxAmount,
		c.volume+len(val) > c.c.conf.CacheMaxVolume:

		if err = c.cleanDown(len(val)); err != nil {
			return err
		}

	}

	var it = &item{rc: rc, cc: rc, val: val}

	it.touch(c.c.conf.CachePolicy)
	c.is[key] = it

	c.amount++
	c.volume += len(val)

	return err
}

// create item with fc > 0; e.g.
// add data to the filling item
func (c *Cache) putFillingItem(
	val []byte,
	rc int,
	it *item, // filling item
) (
	err error,
) {

	if c.enable == false { //nolint:staticcheck
		return err
	}

	if len(val) > c.c.conf.CacheMaxItemSize {
		return err
	}

	if rc == 0 {
		return err // don't cache stale values
	}

	switch {
	case c.amount+1 > c.c.conf.CacheMaxAmount,
		c.volume+len(val) > c.c.conf.CacheMaxVolume:

		if err = c.cleanDown(len(val)); err != nil {
			return err
		}

	}

	it.val = val
	it.rc = rc // real
	it.cc = rc // real

	it.touch(c.c.conf.CachePolicy)

	c.amount++
	c.volume += len(val)

	return err
}

func incr(cc, inc int) (dcc int) {
	if cc+inc < 0 {
		return // 0
	}
	return cc + inc
}

// getFilling is Get for fillers, where the hard rc is rc minus fc. A hard rc above zero
// guarantees the whole subtree is stored, so a filler can skip it safely.
func (c *Cache) getFilling(
	key cipher.SHA256,
	inc int,
	it *item,
) (
	val []byte,
	rc int,
	err error,
) {

	var urc uint32
	val, urc, err = c.db().Get(key, inc)
	c.stat.addDBGet(inc)

	if err != nil {
		return
	}

	rc = int(urc) - it.fc

	err = c.putFillingItem(val, int(urc), it)
	return
}

// getNoCache is Get that neither adds the item to the cache nor touches it.
func (c *Cache) getNoCache(
	key cipher.SHA256,
	inc int,
) (
	val []byte,
	rc int,
	err error,
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	var it, ok = c.is[key]

	if ok == true { //nolint:staticcheck
		if it.isWanted() == true { //nolint:staticcheck
			return nil, 0, data.ErrNotFound
		}

		// nothing wrong with caching a filling item

		if it.isFilling() == true { //nolint:staticcheck
			return c.getFilling(key, inc, it)
		}

		// the delete below can clean the val field
		val = it.val

		// remove item if it's cc is zero
		if it.cc = incr(it.cc, inc); it.cc == 0 {
			c.delete(key, it) //nolint:errcheck,gosec
		} else {
			c.stat.addCacheGet(inc) // effective cache get
		}

		rc = it.cc - it.fc // hard rc
		return val, rc, err
	}

	// not found in the Cache

	var urc uint32
	val, urc, err = c.db().Get(key, inc)
	c.stat.addDBGet(inc)

	if err != nil {
		return val, rc, err
	}

	rc = int(urc) // hard rc

	// don't put to cache
	return val, rc, err
}

// under lock
func (c *Cache) get(
	key cipher.SHA256,
	inc int,
) (
	val []byte,
	rc int,
	err error,
) {

	var it, ok = c.is[key]

	if ok == true { //nolint:staticcheck
		if it.isWanted() == true { //nolint:staticcheck
			return nil, 0, data.ErrNotFound
		}

		if it.isFilling() == true { //nolint:staticcheck
			return c.getFilling(key, inc, it)
		}

		// the delete below can clean the val field
		val = it.val

		// remove item if it's cc is zero
		if it.cc = incr(it.cc, inc); it.cc == 0 {
			c.delete(key, it) //nolint:errcheck,gosec
		} else {
			c.stat.addCacheGet(inc) // effective cache get
			it.touch(c.c.conf.CachePolicy)
		}

		rc = it.cc - it.fc // hard rc

		return val, rc, err
	}

	// not found in the Cache

	var urc uint32
	val, urc, err = c.db().Get(key, inc)
	c.stat.addDBGet(inc)

	if err != nil {
		return val, rc, err
	}

	rc = int(urc) // hard rc

	err = c.putItem(key, val, rc)
	return val, rc, err
}

// Cached reports whether key is tracked, so DB cleanup must keep it. Never call it
// inside a bbolt Update, which deadlocks with Cache.Set. Use CachedKeys there.
func (c *Cache) Cached(key cipher.SHA256) (yep bool) {

	c.mx.Lock()
	defer c.mx.Unlock()

	_, yep = c.is[key]
	return
}

// CachedKeys snapshots the cached keys, safe to hold during DB IO. It can be slightly
// stale, which only keeps an object on disk one extra sweep.
func (c *Cache) CachedKeys() map[cipher.SHA256]struct{} {
	c.mx.Lock()
	defer c.mx.Unlock()
	out := make(map[cipher.SHA256]struct{}, len(c.is))
	for k := range c.is {
		out[k] = struct{}{}
	}
	return out
}

// Get returns value and rc after adding inc, or data.ErrNotFound. Other errors, except
// ObjectIsTooLargeError, mean data may be lost, and value may still be valid.
func (c *Cache) Get(
	key cipher.SHA256,
	inc int,
) (
	val []byte,
	rc int,
	err error,
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	return c.get(key, inc)
}

// never block
func sendWanted(gc chan<- Object, obj Object) {
	select {
	case gc <- obj:
	default:
	}
}

func (c *Cache) setWanted(
	key cipher.SHA256,
	val []byte,
	inc int,
	it *item,
) (
	rc int,
	err error,
) {

	if len(val) > c.c.conf.MaxObjectSize {
		err = &ObjectIsTooLargeError{key}

		// ignore the inc

		var obj = Object{key, nil, 0, err}

		for gc := range it.fwant {
			sendWanted(gc, obj)
		}

		delete(c.is, key) // force
		return rc, err
	}

	var wincs int // incs of wants (add to fc after)

	// add incs of wants
	for _, winc := range it.fwant {
		wincs += winc
	}

	// A prerequested Get waits with inc 0, its reference already counted.
	// Store that reference; the in-memory CXDS panics on a Set with 0.
	n := inc + wincs
	if n <= 0 {
		n = 1
	}

	// save
	var urc uint32
	urc, err = c.db().Set(key, val, n)
	c.stat.addWritingDBRequest()

	if err != nil {
		return rc, err // DB failure
	}
	c.recordBatchWrite(key)

	rc = int(urc) - (wincs + it.fc) // hard rc

	// send hard rc to wanters
	var obj = Object{key, val, rc, nil}

	for gc := range it.fwant {
		sendWanted(gc, obj)
	}

	it.fwant = nil // not wanted anymore (GC)
	it.fc += wincs // incs of fillers (of wanters)

	err = c.putFillingItem(val, int(urc), it)
	return rc, err
}

func (c *Cache) setFilling(
	key cipher.SHA256,
	val []byte, //nolint:unparam
	inc int,
	it *item,
) (
	rc int,
	err error,
) {

	// The item is filling with its value in the DB, and either the cache is disabled or
	// cleanDown will drop it.

	// in both cases we have to access DB

	// A filling item exists in the DB, so skip the size check. incItem equals incFilling for
	// filling items.

	rc, err = c.incFilling(key, inc, it)
	if err == data.ErrNotFound {
		// A filling item's backing can be deleted while the placeholder stays. Set has the
		// value, so write it again, or the treestore publisher freezes (#4036).
		if len(val) == 0 {
			return rc, err // nothing to restore with
		}
		if len(val) > c.c.conf.MaxObjectSize {
			return rc, &ObjectIsTooLargeError{key}
		}
		// Add the pending filler incs (it.fc) so the stored rc counts them too, like setWanted.
		var urc uint32
		if urc, err = c.db().Set(key, val, inc+it.fc); err != nil {
			return rc, err
		}
		c.recordBatchWrite(key)
		c.stat.addWritingDBRequest()
		rc = int(urc) - it.fc
		err = c.putFillingItem(val, int(urc), it)
	}
	return rc, err
}

// Set adds value to DB and to the Cache if it's enabled.
// The inc argument must be greater then zero
func (c *Cache) Set(
	key cipher.SHA256,
	val []byte,
	inc int,
) (
	rc int,
	err error,
) {

	if inc <= 0 {
		panic("invalid inc argument of Set method: " + fmt.Sprint(inc))
	}

	c.mx.Lock()
	defer c.mx.Unlock()

	var it, ok = c.is[key]

	if ok == true { //nolint:staticcheck

		if it.isWanted() == true { //nolint:staticcheck
			return c.setWanted(key, val, inc, it)
		}

		if it.isFilling() == true { //nolint:staticcheck
			return c.setFilling(key, val, inc, it)
		}

		// the delete below can clean the it.val
		val = it.val //nolint:ineffassign,staticcheck

		// remove item if it's cc is zero
		if it.cc = incr(it.cc, inc); it.cc == 0 {
			c.delete(key, it) //nolint:errcheck,gosec // not effective cache set //nolint:gosec
		} else {
			c.stat.addWritingCacheRequest() // effective cache set
			it.touch(c.c.conf.CachePolicy)
		}

		rc = it.cc - it.fc // hard rc
		return rc, err

	}

	// not found in the cache

	if len(val) > c.c.conf.MaxObjectSize {
		err = &ObjectIsTooLargeError{key}
		return rc, err
	}

	var urc uint32
	urc, err = c.db().Set(key, val, inc)
	c.stat.addWritingDBRequest()

	if err != nil {
		return rc, err
	}
	c.recordBatchWrite(key)

	rc = int(urc)
	err = c.putItem(key, val, rc)
	return rc, err
}

func (c *Cache) incFilling(
	key cipher.SHA256,
	inc int,
	it *item,
) (
	rc int,
	err error,
) {

	var (
		urc uint32
		val []byte
	)

	if c.enable == true { //nolint:staticcheck
		val, urc, err = c.db().Get(key, inc)
	} else {
		urc, err = c.db().Inc(key, inc)
	}

	c.stat.addDBGet(inc)

	if err != nil {
		return
	}

	rc = int(urc) - it.fc // hard rc

	err = c.putFillingItem(val, int(urc), it)
	return
}

func (c *Cache) incItem(
	key cipher.SHA256, // :
	inc int, //           :
	it *item, //          :
) (
	rc int, //            :
	err error, //         :
) {

	if it.isWanted() == true { //nolint:staticcheck
		return 0, data.ErrNotFound
	}

	if it.isFilling() == true { //nolint:staticcheck
		rc, err = c.incFilling(key, inc, it)
		if err == data.ErrNotFound {
			// The Inc path cannot repair a lost backing (#4088), so name the object. %w keeps
			// ErrNotFound for isMissingObject.
			err = fmt.Errorf("filling object %s missing CXDS backing (Inc path, unrepairable): %w", key.Hex()[:16], err)
		}
		return rc, err
	}

	// remove item if it's cc is zero
	if it.cc = incr(it.cc, inc); it.cc == 0 {
		c.delete(key, it) //nolint:errcheck,gosec,gosec
	} else {
		c.stat.addCacheGet(inc) // effective cache get
		it.touch(c.c.conf.CachePolicy)
	}

	rc = it.cc - it.fc // hard rc
	return rc, err
}

// under lock
func (c *Cache) inc(
	key cipher.SHA256, // :
	inc int, //           :
) (
	rc int, //            :
	err error, //         :
) {

	var it, ok = c.is[key]

	if ok == true { //nolint:staticcheck
		return c.incItem(key, inc, it)
	}

	// not found in the Cache

	// get only if cache enabled

	var (
		urc uint32
		val []byte
	)

	if c.enable == true { //nolint:staticcheck
		val, urc, err = c.db().Get(key, inc)
	} else {
		urc, err = c.db().Inc(key, inc)
	}

	c.stat.addDBGet(inc)

	if err != nil {
		return rc, err
	}

	err = c.putItem(key, val, int(urc))
	return rc, err

}

// Inc used to change rc of an existing value
func (c *Cache) Inc(
	key cipher.SHA256, // :
	inc int, //           :
) (
	rc int, //            :
	err error, //         :
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	return c.inc(key, inc)
}

// filling related methods

// Want sends the object on a buffered channel once, since sends never block. The filler
// must later call Unwant and Finc to apply or reject its incs.
func (c *Cache) Want(
	key cipher.SHA256,
	gc chan<- Object,
	inc int,
) (
	err error,
) {
	_, err = c.want(key, gc, inc, true)
	return
}

// WantArriving is Want with inc 0 for serving a peer. It waits only if a filler wants
// the object, else returns false and registers nothing.
func (c *Cache) WantArriving(
	key cipher.SHA256,
	gc chan<- Object,
) (
	ok bool,
	err error,
) {
	return c.want(key, gc, 0, false)
}

func (c *Cache) want(
	key cipher.SHA256,
	gc chan<- Object,
	inc int,
	create bool,
) (
	_ bool,
	err error,
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	var it, ok = c.is[key]

	if ok == true { //nolint:staticcheck

		if it.isWanted() == true { //nolint:staticcheck
			it.fwant[gc] += inc
			return true, err
		}

		if it.isFilling() == true { //nolint:staticcheck // but not wanted

			var (
				val []byte
				rc  int
			)

			if val, rc, err = c.getFilling(key, inc, it); err != nil {

				if err == data.ErrNotFound {
					if !create {
						return false, nil
					}
					it.fwant = map[chan<- Object]int{gc: inc} // want
					return true, nil
				}

				return false, err // DB failure
			}

			// found

			// the getFilling method returns hard rc, but we have to
			// subtract the inc from it to make it real hard

			it.fc += inc
			sendWanted(gc, Object{key, val, rc - inc, nil})

			return true, err
		}

		// regular item in the cache

		it.fc += inc
		sendWanted(gc, Object{key, it.val, it.cc - it.fc, nil})

		if inc == 0 {
			c.stat.addReadingCacheRequest() // effective
		} else {
			c.stat.addWritingCacheRequest() // effective
		}

		it.touch(c.c.conf.CachePolicy)
		return true, err

	}

	// not in cache, but it can be in DB

	var (
		urc uint32
		val []byte
	)

	val, urc, err = c.db().Get(key, inc)
	c.stat.addDBGet(inc)

	if err != nil {

		if err == data.ErrNotFound {
			if !create {
				return false, nil
			}
			// create wanted item
			it = new(item)
			it.fwant = map[chan<- Object]int{gc: inc}
			c.is[key] = it
			return true, nil
		}

		return false, err // DB failure
	}

	// found

	sendWanted(gc, Object{key, val, int(urc) - inc, nil})

	// Add to c.is only if putFillingItem caches the value, or a declined one leaves a
	// phantom entry that is never evicted and leaks memory.

	it = new(item)
	it.fc = inc

	if err = c.putFillingItem(val, int(urc), it); err != nil {
		return true, err
	}
	if len(it.val) != 0 { // putFillingItem cached the value
		c.is[key] = it
	}
	// A value that is not cached keeps the reference just taken: Finc finds no item,
	// so an apply leaves it to the Root and a reject gives it back.
	return true, err
}

// Unwant used to unsibscribe after the Want, if,
// by some reasons, the object is not wanted anymore
func (c *Cache) Unwant(
	key cipher.SHA256,
	gc chan<- Object,
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	if it := c.is[key]; it != nil && it.fwant != nil {
		delete(it.fwant, gc)
		if len(it.fwant) == 0 {
			it.fwant = nil // GC
			// not wanted, not filling, not regular
			if it.fc == 0 && len(it.val) == 0 {
				delete(c.is, key)
			}
		}
	}

}

// SetWanted is Set for wanted values only. It never returns a "not wanted" error.
func (c *Cache) SetWanted(
	key cipher.SHA256,
	val []byte,
) (
	rc int,
	err error,
) {

	c.mx.Lock()
	defer c.mx.Unlock()

	var it, ok = c.is[key]

	if ok == false { //nolint:staticcheck
		return
	}

	if it.isWanted() == false { //nolint:staticcheck
		return
	}

	return c.setWanted(key, val, 0, it)
}

// Finc applies (inc > 0) or rejects a filler's incs on a filling item. Call it only
// after Want delivers the item, and never for an erroneous one.
func (c *Cache) Finc(
	key cipher.SHA256,
	inc int,
) (
	err error,
) {

	if inc == 0 {
		panic("(Cache).Finc called with zero for: " + key.Hex()[:7])
	}

	c.mx.Lock()
	defer c.mx.Unlock()

	var it, ok = c.is[key]

	if !ok || it.fc == 0 {
		// A plain reference to an object the filler found stored. A reject
		// gives it back, or the next fill skips the subtree as held.
		if inc < 0 {
			_, err = c.inc(key, inc)
		}
		return err
	}

	// apply

	if inc > 0 {

		it.fc -= inc

		if it.fc > 0 {
			return err
		}

		if it.fc < 0 {
			// Clamp a negative fc to zero instead of panicking. The worst case is a leaked filling
			// slot, not data corruption.
			log.Printf("[CXO] Finc apply clamped negative fc to 0 for %s (was %d, inc %d)",
				key.Hex(), it.fc+inc, inc)
			it.fc = 0
		}

		// the fc is zero

		// else, the fc is 0 (remove if it's filling)

		if it.isWanted() == true { //nolint:staticcheck
			return err // can't remove wanted item
		}

		if len(it.val) == 0 { // filling item (filling only)
			delete(c.is, key)
		}

		// a filling items turns to be a regular (since the fc is zero)

		// keep
		it.touch(c.c.conf.CachePolicy)
		return err
	}

	// reject

	it.fc += inc // fc = fc - abs(inc)

	if it.fc < 0 {
		// Same recovery as the apply branch — see comment above.
		log.Printf("[CXO] Finc reject clamped negative fc to 0 for %s (was %d, inc %d)",
			key.Hex(), it.fc-inc, inc)
		it.fc = 0
	}

	_, err = c.incItem(key, inc, it) // in db
	// incItem keeps an item whose value it could not cache. Left here it would
	// hide the stored object from RemoveObjects.
	if it.fc == 0 && it.isFilling() && !it.isWanted() && c.is[key] == it {
		delete(c.is, key)
	}
	return err
}
