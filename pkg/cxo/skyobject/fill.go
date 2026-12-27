// Package skyobject pkg/cxo/skyobject/fill.go c2-net-cxo
package skyobject

import (
	"log"
	"sync"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A Filler implements registry.Splitter interface
// and used for filling.
type Filler struct {
	c *Container
	r *registry.Root

	reg *registry.Registry

	rq chan<- cipher.SHA256

	mx   sync.Mutex
	incs map[cipher.SHA256]int
	pre  map[cipher.SHA256]struct{} // prerequested by RC

	fetched []cipher.SHA256 // got from peers, recorded as the delta of r

	skip FillSkip // what not to fetch, see FillSkipSet

	verify bool    // walk held subtrees too, see FillVerifyMark
	held   *Filler // the Splitter for held subtrees when verify is set
	heldOf *Filler // set on held: the Filler it reads and fetches for

	limit chan struct{} // max

	errq chan error

	await sync.WaitGroup

	closeq chan struct{}
	closeo sync.Once
}

//
// methods of the registry.Splitter
//

// Registry of the Filler
func (f *Filler) Registry() (reg *registry.Registry) {
	if f.heldOf != nil {
		return f.heldOf.reg
	}
	return f.reg
}

func (f *Filler) get(
	key cipher.SHA256,
	inc int,
) (
	val []byte,
	rc int,
	err error,
) {

	// try to get from DB first
	val, rc, err = f.c.Get(key, inc) // incrementing the rc to hold the object

	if err == nil {
		if inc > 0 {
			rc = f.inc(key, rc) // ++
		}
		return val, rc, err
	}

	if err != data.ErrNotFound {
		return nil, 0, err
	}

	err = nil // clear if it's data.ErrNotFound

	// not found
	var gc = make(chan Object, 1) // wait for the object

	f.c.Want(key, gc, inc)    //nolint:errcheck,gosec
	defer f.c.Unwant(key, gc) // to be memory safe

	// requset the object using the rq channel
	if f.requset(key) == false { //nolint:staticcheck
		return val, rc, ErrTerminated
	}

	select {
	case obj := <-gc:
		if err = obj.Err; err != nil {
			return val, rc, err
		}
		val = obj.Val
		if inc > 0 {
			rc = f.inc(key, obj.RC)
		} else {
			rc = obj.RC
		}
		f.addFetched(key)
	case <-f.closeq:
		// The object may have been stored for this want as the filler
		// closed, which counted its inc. Record it so a reject gives it back.
		f.c.Unwant(key, gc)
		select {
		case obj := <-gc:
			if obj.Err == nil && inc > 0 {
				f.inc(key, obj.RC)
			}
		default:
		}
		err = ErrTerminated
	}

	return val, rc, err
}

// Pre used to prerequest an item to get it late. The Get increments
// filling rc in the Cache. And to not increment the rc twice for
// an item this method used. The method doesn't return value, because
// nobobdy need it. The Pre used to obtain "hard rc" of an item
func (f *Filler) Pre(key cipher.SHA256) (rc int, err error) {
	if f.heldOf != nil {
		_, rc, err = f.heldOf.getHeld(key)
		return rc, err
	}
	if _, rc, err = f.get(key, 1); err != nil {
		return
	}

	f.mx.Lock()
	defer f.mx.Unlock()

	f.pre[key] = struct{}{} // set
	return
}

func (f *Filler) isPrerequested(key cipher.SHA256) (ok bool) {
	f.mx.Lock()
	defer f.mx.Unlock()

	_, ok = f.pre[key]
	return
}

// Get object from DB or request it usung provided
// channel. The Get increments references counter
// of value
func (f *Filler) Get(key cipher.SHA256) (val []byte, rc int, err error) {

	if f.heldOf != nil {
		return f.heldOf.getHeld(key)
	}

	var inc = 1

	if f.isPrerequested(key) == true { //nolint:staticcheck
		inc = 0 // prerequested
	}

	val, rc, err = f.get(key, inc)
	return
}

// Fail used to terminate the Filler with
// provided error
func (f *Filler) Fail(err error) {
	if f.heldOf != nil {
		f.heldOf.Fail(err)
		return
	}
	select {
	case f.errq <- err:
	case <-f.closeq:
	}
}

//
// internal methods
//

// if the item was requested by this filler,
// then we can force split* methods to skip it
// even if the item relates to this filling
// Root only (is not hard)
func (f *Filler) inc(key cipher.SHA256, drc int) (rc int) {
	f.mx.Lock()
	defer f.mx.Unlock()

	rc = drc

	var finc, ok = f.incs[key]

	if ok == true { //nolint:staticcheck
		rc++
	}

	f.incs[key] = finc + 1 // +1 want (+1 finc)
	return
}

func (f *Filler) addFetched(key cipher.SHA256) {
	f.mx.Lock()
	defer f.mx.Unlock()
	if len(f.fetched) < DeltaMaxKeys {
		f.fetched = append(f.fetched, key)
	}
}

func (f *Filler) requset(key cipher.SHA256) (ok bool) {

	select {
	case f.rq <- key:
		ok = true
	case <-f.closeq:
	}
	return
}

// Close terminates the Split walking and waits for
// goroutines the split creates
func (f *Filler) Close() {
	f.closeo.Do(func() {
		// Close closeq under f.mx so it is serialized against the
		// await.Add in Go. Once closeq is closed, Go no longer adds
		// new goroutines, so the Wait below observes the final count
		// and cannot return while a still-to-be-spawned Split escapes
		// it (the Add-after-Wait leak that let a Split goroutine touch
		// the filler after Close returned).
		f.mx.Lock()
		close(f.closeq)
		f.mx.Unlock()
		f.await.Wait()
	})
}

// Fill given Root returns Filler that fills given
// Root object. To request objects, the DB doesn't
// have, given rq channel used. The Fill used by
// the node package to fill Root objects. The filler
// must be closed after using
func (c *Container) Fill(
	r *registry.Root, //        : the Root to fill
	rq chan<- cipher.SHA256, // : request object from peers
	maxParall int, //           : max subtrees processing at the same time
) (
	f *Filler, //               : the Filler
) {

	f = new(Filler)

	f.c = c
	f.r = r

	f.rq = rq
	f.incs = make(map[cipher.SHA256]int)
	f.pre = make(map[cipher.SHA256]struct{})
	f.skip = c.fillSkipOf(r.Pub)
	if f.verify = c.fillVerifyMarked(r.Pub); f.verify {
		f.held = &Filler{heldOf: f}
	}

	if maxParall > 0 {
		f.limit = make(chan struct{}, maxParall)
	}

	f.errq = make(chan error, 1)
	f.closeq = make(chan struct{})

	return
}

func (f *Filler) apply() {
	for key, inc := range f.incs {
		if err := f.c.Finc(key, inc); err != nil {
			log.Printf("[CXO] filler apply: failed to increment ref count for %s: %v", key.Hex(), err)
		}
	}
}

func (f *Filler) reject() {
	for key, inc := range f.incs {
		if err := f.c.Finc(key, -inc); err != nil {
			log.Printf("[CXO] filler reject: failed to decrement ref count for %s: %v", key.Hex(), err)
		}
	}
}

func (f *Filler) acquire() (parall bool) {

	if f.limit == nil { // no limit
		parall = true
		return
	}

	select {
	case f.limit <- struct{}{}: // limit
		parall = true
	default:
		// limit reached
	}

	return

}

// Go performs some task dependig on parallelism.
func (f *Filler) Go(fn func()) {
	if f.heldOf != nil {
		f.heldOf.Go(fn)
		return
	}

	if f.acquire() == true { //nolint:staticcheck

		// parallel

		// Register the goroutine under f.mx so the Add is serialized
		// against close(f.closeq) in Close. If the filler is already
		// closing, don't spawn: release the acquired limit slot and
		// bail, so no goroutine can escape Close's await.Wait and read
		// the filler after it has been torn down and its memory reused.
		f.mx.Lock()
		select {
		case <-f.closeq:
			f.mx.Unlock()
			if f.limit != nil {
				<-f.limit // release the slot acquire took
			}
			return
		default:
		}
		f.await.Add(1)
		f.mx.Unlock()

		// Hold the slot while fn runs, so maxParall bounds the goroutines
		// waiting on objects. Nested Go calls past the cap run inline.
		go func() {
			defer f.await.Done()
			if f.limit != nil {
				defer func() { <-f.limit }()
			}
			fn()
		}()

		return
	}

	// otherwise, in the very goroutine

	fn()

}

// Run the Filler. The Run method blocks
// until finish or first error
func (f *Filler) Run() (err error) {

	// save Root

	if _, err = f.c.Set(f.r.Hash, f.r.Encode(), 1); err != nil {
		return err
	}

	f.inc(f.r.Hash, 0) // increment

	defer func() {
		if err != nil {
			f.r.Full = false // reset
			f.reject()
		} else {
			f.apply()
		}
	}()

	if err = f.getRegistry(); err != nil {
		return err
	}

	for _, dr := range f.r.Refs {

		// the closure is data-race protection
		func(dr registry.Dynamic) {
			f.Go(func() { dr.Split(f) })
		}(dr)

	}

	var done = make(chan struct{})

	go func() {
		f.await.Wait() // wait group
		close(done)
	}()

	select {
	case err = <-f.errq:
	case <-done:
		// A Close from outside also ends the goroutines, with objects missing.
		select {
		case <-f.closeq:
			return ErrTerminated
		default:
		}
		f.r.Full = true // full!
		if _, err = f.c.AddRoot(f.r); err == nil {
			if f.verify {
				f.c.fillVerifyClear(f.r.Pub)
			}
			f.mx.Lock()
			f.c.RecordDelta(f.r.Pub, f.r.Nonce, f.r.Seq, f.fetched)
			f.mx.Unlock()
		}
	}

	f.Close() //nolint:errcheck,gosec

	return err
}

func (f *Filler) getRegistry() (err error) {

	if f.r.Reg == (registry.RegistryRef{}) {
		return ErrBlankRegistryRef
	}

	// incrementing
	if _, _, err = f.Get(cipher.SHA256(f.r.Reg)); err != nil {
		return
	}

	var reg *registry.Registry

	if reg, err = f.c.Registry(f.r.Reg); err != nil {
		return
	}

	f.reg = reg

	return
}

// StructSkipped reports whether the fill leaves out what this struct refers to.
func (f *Filler) StructSkipped(sch registry.Schema, val []byte) bool {
	if f.heldOf != nil {
		f = f.heldOf
	}
	return f.skip != nil && f.skip(sch.Name(), val)
}

// SplitterHeld returns the Splitter for the subtree of an object the store
// already holds, or nil unless the feed is marked by FillVerifyMark.
func (f *Filler) SplitterHeld() registry.Splitter {
	if f.held == nil {
		return nil
	}
	return f.held
}

// getHeld reads an object below a held one. The held parent already counts
// what is stored, so only an object the store lost is fetched with a count.
func (f *Filler) getHeld(key cipher.SHA256) (val []byte, rc int, err error) {
	if val, _, err = f.c.Get(key, 0); err == nil {
		return val, 1, nil
	}
	if err != data.ErrNotFound {
		return nil, 0, err
	}
	if val, rc, err = f.get(key, 1); err == nil && val != nil {
		rc = 1
	}
	return val, rc, err
}

// FillSkip reports whether a fill leaves out what an encoded struct of the
// named schema refers to. The struct itself is still fetched.
type FillSkip func(schemaName string, val []byte) bool

// FillSkipSet makes fills of feed pk leave out the subtrees skip names. A Root
// filled so counts as full, and a reader of its tree has to skip the same.
func (c *Container) FillSkipSet(pk cipher.PubKey, skip FillSkip) {
	c.fillSkipMx.Lock()
	defer c.fillSkipMx.Unlock()
	if c.fillSkip == nil {
		c.fillSkip = make(map[cipher.PubKey]FillSkip)
	}
	c.fillSkip[pk] = skip
}

func (c *Container) fillSkipOf(pk cipher.PubKey) FillSkip {
	c.fillSkipMx.Lock()
	defer c.fillSkipMx.Unlock()
	return c.fillSkip[pk]
}

// FillVerifyMark makes fills of feed pk walk every object of the tree, held
// ones included, and fetch what the store lost. It lasts until one completes.
func (c *Container) FillVerifyMark(pk cipher.PubKey) {
	c.fillVerifyMx.Lock()
	defer c.fillVerifyMx.Unlock()
	if c.fillVerify == nil {
		c.fillVerify = make(map[cipher.PubKey]struct{})
	}
	c.fillVerify[pk] = struct{}{}
}

func (c *Container) fillVerifyMarked(pk cipher.PubKey) bool {
	c.fillVerifyMx.Lock()
	defer c.fillVerifyMx.Unlock()
	_, ok := c.fillVerify[pk]
	return ok
}

func (c *Container) fillVerifyClear(pk cipher.PubKey) {
	c.fillVerifyMx.Lock()
	defer c.fillVerifyMx.Unlock()
	delete(c.fillVerify, pk)
}
