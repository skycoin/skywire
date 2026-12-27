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

// An Object represents DB object
// that is []byte, its hash and
// references counter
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

	// the points is time.Now().Unix() or number of acesses;
	// e.g. the points is LRU or LFU number and depends on
	// the cache policy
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

	// batchTx, when non-nil, redirects c.db()'s view of the underlying
	// CXDS to a transaction-scoped handle pinned by a WithBatch call.
	// Every Cache.Set / Cache.Get / Cache.Inc that fires while a batch
	// is active runs its bbolt work inside that single tx instead of
	// opening its own — collapsing the publisher tree-walk's per-leaf
	// commits into one.
	//
	// Reads happen under c.mx (every Cache write/read path holds it),
	// so concurrent Set/Get/Inc callers serialize their tx use through
	// the mutex; the bbolt tx is never touched by two goroutines at
	// once.
	//
	// The pin is established and torn down so that EVERY goroutine
	// holding c.mx during the tx's lifetime sees it. That is not a
	// nicety: a c.mx holder that misses the pin falls through to the
	// unpinned store and blocks on bbolt's writer lock, which the tx
	// owns — while the tx owner blocks on c.mx. See WithBatch.
	batchTx atomic.Pointer[data.CXDS]

	// batchRec, when non-nil, collects the keys whose object value was
	// (re)written to the batch-scoped CXDS tx during the active WithBatch.
	// If that tx rolls back (fn returned an error), WithBatch evicts these
	// keys from c.is so a value that no longer exists in the store is not
	// left masquerading as cached — the write-behind invariant "value in
	// c.is ⇒ value in the store". Guarded by c.mx like the rest of the
	// Cache; nil outside a WithBatch, so it costs nothing off the publish
	// path. See WithBatch and recordBatchWrite.
	batchRec map[cipher.SHA256]struct{}

	// batchCommitted holds what batchAfterCommit deferred to the commit of
	// the active WithBatch. Guarded by c.mx like batchRec.
	batchCommitted []func() error
	batchUndone    []func() // run, under mx, when the batch is rolled back

	// batchMu lets one WithBatch run at a time. Two at once would each pin a
	// tx and wait on the other: the second holds c.mx while it waits for the
	// writer the first owns, and the first needs c.mx to go on.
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

// db returns the CXDS that subsequent Cache operations should target.
// When a WithBatch call has pinned a transaction-scoped CXDS, db()
// returns that handle so the operation joins the open batch; otherwise
// it returns the underlying store.
//
// Callers must invoke db() while holding c.mx — the same mutex
// WithBatch synchronizes against — so the returned pointer remains
// valid for the duration of the caller's CXDS call.
func (c *Cache) db() data.CXDS {
	if tx := c.batchTx.Load(); tx != nil {
		return *tx
	}
	return c.c.db.CXDS()
}

// WithBatch runs fn with the Cache's underlying CXDS pinned to a
// single transaction-scoped handle. Every Cache.Set / Cache.Get /
// Cache.Inc invoked from fn (directly or transitively, including the
// recursive walks inside Container.Save) runs its bbolt work inside
// that one tx — replacing N per-leaf commits with a single one. fn
// returning nil commits the tx; a non-nil return rolls it back.
//
// LOCK ORDER — the reason this function is shaped the way it is.
//
// Two locks are in play: c.mx and bbolt's writer lock (held for the
// whole of DB.Update / DB.Batch). Everywhere else in the Cache the
// order is c.mx → writer: Cache.Get(key, inc != 0) and Cache.Set on a
// miss take c.mx and then reach bbolt, which needs the writer for the
// refcount bump. This function is the one place that would take them
// the other way round — RunBatch opens the tx (writer) and fn then
// calls back into Cache.Set (c.mx) — and that inversion deadlocked:
//
//	G1 fill:    holds c.mx        → waits for the writer (DB.Batch)
//	G2 publish: holds the writer  → waits for c.mx (Cache.Set in fn)
//
// It wedged the node permanently: the publisher never cleared dirty,
// every later send was silently lost, and teardown hung because the
// cleanup sweep also wants c.mx. Windows CI hit it as a 25-minute
// package timeout in cmd/apps/skychat/pairing, which publishes and
// subscribes on one node by design.
//
// The fix is to make c.mx → writer hold here too, WITHOUT holding c.mx
// across fn (fn's own Cache.Set needs it, and the mutex isn't
// reentrant). Three windows, in order:
//
//  1. Take c.mx BEFORE opening the tx. Anyone already inside the Cache
//     — possibly blocked in bbolt — finishes first, so we never open
//     the writer underneath a c.mx holder that still needs it.
//  2. Store the pin, then release c.mx. From here every arriving Cache
//     op sees the pin and joins our tx, so none of them touches the
//     writer while we own it. fn runs in this window.
//  3. Re-take c.mx BEFORE clearing the pin. Taking it is safe (by (2)
//     no c.mx holder is waiting on the writer) and it drains anyone
//     mid-call on the scoped handle; clearing the pin only afterwards
//     means no goroutine can pick the unpinned store up while the tx
//     is still open. c.mx is released after RunBatch returns, i.e.
//     after the commit.
//
// The cost of step (1) is that Cache operations now also queue behind
// however long the writer takes to become free — including a long
// RemoveObjects sweep. Before, an inc==0 read (bbolt View, no writer)
// could slip past. That is latency, not a cycle: nothing that holds the
// writer ever asks for c.mx (RemoveObjects deliberately snapshots
// CachedKeys up front for this reason), so the wait always ends.
//
// fn must not retain the pinned handle past its return — the tx is
// gone afterward. WithBatch is not reentrant (batchMu and step 1 would
// deadlock against themselves). Concurrent callers take turns on batchMu.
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
	// (1) Claim the Cache before the writer. RunBatch invokes fn
	// synchronously on this goroutine, so this plain bool needs no
	// synchronization of its own.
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

	// Track object-value writes so a rollback can undo their c.is
	// residue (see batchRec). Allocated under c.mx before the pin goes
	// live; cleared under c.mx in step (3).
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
			// A non-nil fn error rolled the tx back: every value it wrote
			// is gone from the store but still sits in c.is (Cache.Set does
			// db().Set THEN putItem). Evict exactly those so a later re-Set
			// takes the miss path and re-persists rather than short-
			// circuiting as a cache hit — the treestore publisher-freeze
			// desync. On a clean commit the writes are durable; keep them.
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

// recordBatchWrite notes that key's object value was (re)written to the
// batch-scoped CXDS tx during an active WithBatch, so a subsequent
// rollback can evict the now-orphaned c.is entry. No-op outside a batch.
// Called with c.mx held.
func (c *Cache) recordBatchWrite(key cipher.SHA256) {
	if c.batchRec != nil {
		c.batchRec[key] = struct{}{}
	}
}

// dropBatchWrites evicts the c.is entries recorded during a WithBatch fn
// that returned an error (the tx rolled back). Their backing values no
// longer exist in the store, so leaving them cached would let a later
// Cache.Set short-circuit as a cache hit and never re-persist them — the
// exact desync behind the long-uptime [stats]/TPD publisher freeze:
// attempt-1's failed encode+save rolls back its object writes, attempt-2's
// self-heal re-encode re-Set's them as no-ops, and the published Root ends
// up referencing objects absent from the CXDS. Raw removal (no db().Inc)
// because the store already discarded these on rollback. Called with
// c.mx held.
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

// Registry returns Registry by reference. The
// Registry looks the Cache first. If it gets Registry
// from DB, then it put the Registry to the Cache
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

	// Value slice (not []*rankItem) so we don't allocate a tiny heap
	// object per cache entry. The backing array is kept on the Cache and
	// reused, since cleanDown runs under the Cache lock on every eviction.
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

	// Pick the victims first, then evict them together: each one with a
	// pending rc change used to write it with its own batched Inc, and a
	// serial run of those waits out bbolt's batch delay per item under c.mx.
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

// if item is filling then it exist in DB, but removed
// from the cache (by the cleanDown, or if the cahe is
// not used (is disabled)); thus if the cache disabled,
// then the getFilling method is just (data.CXDS).Get;
// otherwise, the getFilling load item to the cache, but
// unlike the Get (non filling item), the rc will be a
// 'hard rc', e.g. the 'hard rc' is rc (or cc) - fc;
//
// this way, if an item put to DB by filler has hard rc
// greater then 0, then the item has entire subtree;
// e.g. the hard rc means that item is part of a full
// Root object and it is guaranteed that the item has
// entire subtree in the DB
//
// the guarantee is necessary for fillers; a filler
// can skip subtree (instead of digging it); but a
// filler can not skip subtree if the subtree is a
// subtree of another filler; because if the another
// filler fails, it (the another filler) removes the
// subtree from DB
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

// like the Get, but don't put item into the
// cache if it's not in the cache and don't
// touch the item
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

// Cached returns true if items with given key is cached.
// The item is not value and a cached item may not exist
// in the cache and in DB too. If an item is cached, then
// it should not be removed from DB. Because of write-behind
// caching. Also, in some rare cases, a value can be
// "resurrected" if it's cached (e.g. its rc will be increased
// from zero).
//
// Use this method cleaning up DB.
//
// CAUTION: callers must not be holding any lock that Cache.Set's
// critical section can transitively reach. In particular, never
// call Cached from inside a bbolt.DB.Update callback — Cache.Set
// takes c.mx then opens a bbolt RWTx, so calling Cached from
// within a bbolt RWTx inverts that ordering and deadlocks. For
// iteration patterns, use CachedKeys to snapshot once up front.
func (c *Cache) Cached(key cipher.SHA256) (yep bool) {

	c.mx.Lock()
	defer c.mx.Unlock()

	_, yep = c.is[key]
	return
}

// CachedKeys returns a fresh snapshot of every key currently tracked
// by the cache. The returned set has no ties to the live map — once
// the lock is released the cache can mutate freely, and callers can
// hold the set while doing IO (e.g. bbolt iteration) without risking
// the Cached lock-ordering deadlock.
//
// The snapshot can race with Set: a key that's about to enter the
// cache may be missing, and a key that just left may still appear.
// Callers (DB cleanup) accept that — the goal is "don't delete an
// object the cache might still resurrect", and a slightly stale
// snapshot strictly favors safety: a key that races out of the
// cache after the snapshot was taken is still kept on disk for one
// extra sweep, never deleted while live.
func (c *Cache) CachedKeys() map[cipher.SHA256]struct{} {
	c.mx.Lock()
	defer c.mx.Unlock()
	out := make(map[cipher.SHA256]struct{}, len(c.is))
	for k := range c.is {
		out[k] = struct{}{}
	}
	return out
}

// Get from cache or DB, increasing, leaving as is, or
// reducing references counter. For most reading cases
// the inc argument should be zero. If value doesn't
// exist the Get returns data.ErrNotFound. It's possible
// to get and remove value using the inc argument. The
// Get returns value and new references counter. The Get
// can returns an error that doesn't relate to given
// element. Putting element to the Cache the Get can
// clean up cache to free space, syncing with DB. In this
// case if the synching fails, the Get can returns valid
// value and rc and some error. Anyway, any DB failure
// should be fatal. E.g. all errors except data.ErrNotFound
// and ObjectIsTooLargeError means that data in the DB can
// be lost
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

	// the item is filling, and value in db,
	//
	// (1) cache disabled or
	// (2) the item will be dropped (turned filling)
	//     after cleanDown

	// in both cases we have to access DB

	// but if the item is filling, then it exists in DB
	// and we can avoid size check, and we can call
	// incItem instead of the Set, but for filling items
	// it's equal to call incFilling

	rc, err = c.incFilling(key, inc, it)
	if err == data.ErrNotFound {
		// Filling-invariant repair. A "filling" item (val==nil, so
		// isFilling()==true) is tracked on the assumption that its value
		// still lives in the CXDS — incFilling only Get/Inc's it, never
		// writes. That invariant is violated when the backing object is
		// deleted (refcount GC / prune racing a cache eviction, or a
		// crash-restart residue) while the placeholder lingers in c.is.
		// A plain Inc can't recover, but Set carries the value, so persist
		// it afresh instead of returning "not found".
		//
		// Without this, an evicted object that is ALSO a filling
		// placeholder can never be restored: every re-Set re-hits the
		// missing backing and returns "not found". That is exactly the
		// TPD / [stats] publisher freeze — treestore's self-heal re-encode
		// (#4036) drops its encode cache and re-Set's every object to
		// re-materialize the evicted one, but for a filling placeholder
		// this path silently refused to write, so the retry failed
		// identically and the served Root froze forever (heartbeat
		// "republish failed: not found" every tick). #4036's own test only
		// exercised a cache-DISABLED node, where Set writes straight to the
		// DB and this trap can't arise.
		if len(val) == 0 {
			return rc, err // nothing to restore with
		}
		if len(val) > c.c.conf.MaxObjectSize {
			return rc, &ObjectIsTooLargeError{key}
		}
		// Write with inc PLUS the outstanding filler incs (it.fc), so the
		// stored refcount accounts for both the caller's new reference and
		// the fillers already tracked against this placeholder — mirroring
		// setWanted's inc+wincs accounting. hard rc = urc - it.fc.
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
			// Diagnostic (#4088): the reference-walk Inc path cannot repair a
			// filling placeholder whose CXDS backing was evicted (refcount
			// GC / prune racing eviction) — unlike setFilling (the Set path,
			// which carries the value). Name the object so the treestore
			// publish-freeze log identifies its culprit hash instead of a bare
			// "not found", letting us classify it (Registry/Root/TreeNode) and
			// target the real fix. %w keeps the ErrNotFound sentinel intact for
			// the self-heal's isMissingObject (errors.Is + "not found") checks.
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

//
// filling related methods
//

// Want subscribes to object. If object already exists
// then it will be sent through given channel. If the Want
// called many times with the same channel, then requested
// object will be received once. The Want used for filling
// and have very specific pitfalls. The inc is inc of fillers
// and after the Want, a filler have to call Unwant and Finc
// to notify the cache that this object now is part of a
// full Root objects. Or to notify the cache that filling
// breaks and inc of the object decrements. The cache never
// blocks sending to channels, thus, the channel should be
// buffered.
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

// WantArriving is Want with inc 0 for serving a peer. It sends the object
// if it is stored, or waits for it only if a filler already wants it.
// Otherwise it returns false and registers nothing.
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

	// Create the filling item, but publish it into c.is only if
	// putFillingItem actually caches the value. putFillingItem declines values
	// larger than CacheMaxItemSize, stale (rc==0) values, and everything while
	// the cache is disabled — in each case it leaves it.val unset and touches
	// neither amount nor volume. The original code inserted the item into c.is
	// *before* that call, so a declined value left a phantom val-empty
	// "filling" entry in the map: reported by CachedKeys forever (so
	// RemoveObjects skips the underlying rc==0 CXDS object) yet never fillable
	// or evictable. That phantom — one per >1 MiB snapshot leaf served to a
	// subscriber after its Root was superseded — is the TPD-publisher heap leak
	// under attached subscribers (~80 MB/min, OOM in hours).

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

// SetWanted is like the Set, but is set value
// only if the value is wanted. The SetWanted
// never returns "not wanted" error.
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

// Finc is like the Inc, but it used by fillers to
// apply incs of filler or reject them. See the
// Want for details. The method does nothing is
// item with given key is not a filling item.
// If the inc argument greater then zero, then
// it is the apply. Otherwise, it is the reject.
// The Finc must be called after the moment when
// item received through gc channell passed to
// the Want method. The Finc must not be called
// if the received item is erroneous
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
			// Refcount inconsistency: a filler decremented fc by
			// more than the cache's recorded Inc total. Likely a
			// duplicate Finc on the same filler.incs map, or an
			// Inc/Finc mismatch across overlapping fillers. The
			// historical behavior was to panic — that's a hard
			// process kill that observably restarts TPD on prod
			// every 30-40s. Clamp to zero and continue so the
			// process stays alive; the worst case is a leaked
			// filling-item slot, not data corruption.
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
