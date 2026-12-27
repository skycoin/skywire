// Package skyobject pkg/cxo/skyobject/unpack.go c2-net-cxo
package skyobject

import (
	"errors"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

type unpackItem struct {
	inc     int  // saved times
	dec     int  // used times
	created bool // created
}

// An Unpack implements registry.Pack
// and used to change or cerate a Root
type Unpack struct {
	m     map[cipher.SHA256]*unpackItem // hash -> rc
	c     *Container                    // Set method
	*Pack                               // other methods
	sk    cipher.SecKey                 // owner
	batch *data.CXDS                    // the batch that forgets m on rollback
}

// batchJoin empties m when the open batch is rolled back. Its counts are undone
// then, and giving them back again would take away those of other Roots.
func (u *Unpack) batchJoin() {
	if tx := u.c.batchTx.Load(); tx != nil && tx != u.batch {
		u.batch = tx
		u.c.batchAfterRollback(func() { clear(u.m) })
	}
}

func (u *Unpack) reset() {
	for _, ui := range u.m {
		ui.dec = 0
	}
}

// Set value
func (u *Unpack) Set(key cipher.SHA256, val []byte) (err error) {

	u.batchJoin()
	var rc int
	if rc, err = u.c.Set(key, val, 1); err != nil {
		return
	}

	var ui, ok = u.m[key]

	if ok == false { //nolint:staticcheck
		ui = new(unpackItem)
		u.m[key] = ui
	}

	ui.inc++
	// Sticky, because a later duplicate Set with rc>1 must not clear created. Otherwise Save
	// skips the subtree, its children drop to rc=0, and RemoveObjects deletes them.
	if rc == 1 {
		ui.created = true
	}

	return
}

// Add value
func (u *Unpack) Add(val []byte) (key cipher.SHA256, err error) {

	key = cipher.SumSHA256(val)
	err = u.Set(key, val) // use Set of the Unpack
	return

}

// Unpack creates an Unpack with the given registry, to modify a Root and Save the changes.
func (c *Container) Unpack(
	sk cipher.SecKey,
	reg *registry.Registry,
) (
	up *Unpack,
	err error,
) {

	if reg == nil {
		err = errors.New("Registry is nil")
		return
	}

	if err = sk.Verify(); err != nil {
		return
	}

	up = &Unpack{
		sk:   sk,
		c:    c,
		m:    make(map[cipher.SHA256]*unpackItem),
		Pack: c.getPack(reg),
	}

	c.AddRegistryToCache(reg) // cache

	return

}

// Save saves the Root, which needs Pub and Nonce set. It sets Seq to the next one, the
// timestamp, Hash and Prev, and signs it.
func (c *Container) Save(up *Unpack, r *registry.Root) (err error) {

	// save the Root recursive

	if r.Pub == (cipher.PubKey{}) {
		return errors.New("blank Pub field of the Root")
	}

	if r.Nonce == 0 {
		return errors.New("zero Nonce field of the Root")
	}

	// check out Registry

	if rr := up.Registry().Reference(); r.Reg == (registry.RegistryRef{}) {

		r.Reg = rr // set

	} else if r.Reg != rr {

		if len(r.Refs) != 0 {
			return errors.New("can't change Registry of non-blank Root")
		}

		r.Reg = rr // set this if the Root is empty

	}

	up.batchJoin()

	// walk the Root first

	var created = make(map[cipher.SHA256]struct{}) // new to the CXDS, for the delta

	defer func() {
		if err != nil {
			up.reset()
		}
	}()

	for _, dr := range r.Refs {

		err = dr.Walk(up, func(
			hash cipher.SHA256, // :
			_ int, //              :
		) (
			deepper bool, //       :
			err error, //          :
		) {

			if hash == (cipher.SHA256{}) {
				return deepper, err
			}

			// go deepper only if the object was created

			var ui, ok = up.m[hash]

			if ok == false { //nolint:staticcheck
				// The object already exists in CXDS, so increment its rc.

				if _, err = c.Inc(hash, 1); err != nil {
					return deepper, err
				}
				up.m[hash] = &unpackItem{inc: 1, dec: 1} // for Close

				return deepper, err // false, nil
			}

			// ui.inc counts saves and ui.dec counts uses, and an object may be saved many times. At the
			// end Save calls c.Inc(key, ui.dec - ui.inc) where nonzero, to make CXDS rc actual.

			ui.dec++ // used
			deepper = ui.created
			if deepper {
				created[hash] = struct{}{}
			}
			return deepper, err

		})

		if err != nil {
			return err
		}

	}

	// ok, let's save the Root

	// check out Index first (has feed)
	if c.ContainsFeed(r.Pub) == false { //nolint:staticcheck
		return data.ErrNoSuchFeed
	}

	// number and sign the Root; it is indexed last, below
	var val []byte

	if val, err = c.Index.saveRootPrepare(up, r); err != nil {
		return err
	}

	// save the Root in CXDS

	if err = up.Set(r.Hash, val); err != nil {
		return err
	}

	// save registry

	if err = up.Set(cipher.SHA256(r.Reg), up.Registry().Encode()); err != nil {
		return err
	}

	if ui := up.m[cipher.SHA256(r.Reg)]; ui != nil && ui.created {
		created[cipher.SHA256(r.Reg)] = struct{}{}
	}

	// make rc of related objects actual

	for key, ui := range up.m {

		if key == r.Hash || key == cipher.SHA256(r.Reg) {
			ui.dec++
		}

		var inc = ui.dec - ui.inc

		if inc < 0 {
			// decrement
			if _, err = c.Inc(key, inc); err != nil {
				return err // leave the CXDS broken if an error occurred
			}
			ui.inc = ui.dec // what Close gives back when the Root is not indexed
		}

	}

	// Index the Root only once the objects it names are stored. Inside a
	// batch that is after its commit, so a kill never leaves a Root without them.
	if err = c.Cache.batchAfterCommit(func() error {
		if err := c.Index.saveRootCommit(r); err != nil {
			up.reset()
			return err
		}
		clear(up.m) // saved
		return nil
	}); err != nil {
		return err
	}

	c.RecordDelta(r.Pub, r.Nonce, r.Seq, c.saveDelta(up.Pack, r, created))
	return err
}

// saveDelta lists, in walk order, the objects subscribers may lack. Those are ones Save
// created and ones this node got lately for another Root, as with a relayed feed.
func (c *Container) saveDelta(p *Pack, r *registry.Root, created map[cipher.SHA256]struct{}) (keys []cipher.SHA256) {
	seen := make(map[cipher.SHA256]struct{})
	recent := c.deltas.recentElsewhere(r.Pub, r.Nonce)
	for _, dr := range r.Refs {
		err := dr.Walk(p, func(hash cipher.SHA256, _ int) (bool, error) {
			if hash == (cipher.SHA256{}) {
				return false, nil
			}
			if _, ok := seen[hash]; ok {
				return false, nil
			}
			if _, ok := created[hash]; !ok && !recent(hash) {
				return false, nil
			}
			seen[hash] = struct{}{}
			keys = append(keys, hash)
			if len(keys) >= DeltaMaxKeys {
				return false, registry.ErrStopIteration
			}
			return true, nil
		})
		if err != nil || len(keys) >= DeltaMaxKeys {
			break
		}
	}
	if _, ok := created[cipher.SHA256(r.Reg)]; ok {
		keys = append(keys, cipher.SHA256(r.Reg))
	}
	return keys
}

// saveRootPrepare numbers, encodes and signs r as the next Root of its head.
// It writes nothing, so the objects r names can be stored before r is indexed.
func (i *Index) saveRootPrepare(
	up *Unpack,
	r *registry.Root,
) (
	val []byte,
	err error,
) {

	i.mx.Lock()
	defer i.mx.Unlock()

	var (
		lastSeq  uint64
		lastHash cipher.SHA256
	)

	err = i.c.db.IdxDB().Tx(func(fs data.Feeds) (err error) { //nolint:errcheck,gosec
		var hs data.Heads
		if hs, err = fs.Heads(r.Pub); err != nil {
			return err // no such feed
		}
		var roots data.Roots
		if roots, err = hs.Roots(r.Nonce); err != nil {
			if err == data.ErrNoSuchHead {
				return nil // the first Root of the head
			}
			return err
		}
		return roots.Descend(func(dr *data.Root) (err error) {
			lastSeq = dr.Seq
			lastHash = dr.Hash
			return data.ErrStopIteration // enough
		})
	})

	if err != nil {
		return val, err
	}

	r.Seq, r.Prev = 0, cipher.SHA256{}
	if lastHash != (cipher.SHA256{}) {
		r.Seq = lastSeq + 1
		r.Prev = lastHash
	}

	r.Time = time.Now().UnixNano()

	val = r.Encode()
	r.Hash = cipher.SumSHA256(val)
	r.Full = true

	r.Sig, err = cipher.SignHash(r.Hash, up.sk)
	return val, err
}

// errSaveRootRaced is a Root another save numbered the same way first.
var errSaveRootRaced = errors.New("another Root of the head was saved meanwhile")

// saveRootCommit indexes r, which saveRootPrepare numbered, if the head
// still ends where it did then.
func (i *Index) saveRootCommit(r *registry.Root) (err error) {

	i.mx.Lock()
	defer i.mx.Unlock()

	var dr = &data.Root{
		Seq:  r.Seq,
		Prev: r.Prev,
		Hash: r.Hash,
		Sig:  r.Sig,
		Time: r.Time,
	}

	err = i.c.db.IdxDB().Tx(func(fs data.Feeds) (err error) { //nolint:errcheck,gosec
		var hs data.Heads
		if hs, err = fs.Heads(r.Pub); err != nil {
			return err // no such feed
		}
		var roots data.Roots
		if roots, err = hs.Add(r.Nonce); err != nil {
			return err
		}
		var lastHash cipher.SHA256
		err = roots.Descend(func(dr *data.Root) (err error) {
			lastHash = dr.Hash
			return data.ErrStopIteration
		})
		if err != nil {
			return err
		}
		if lastHash != r.Prev {
			return errSaveRootRaced
		}
		return roots.Set(dr)
	})

	if err != nil {
		return err
	}

	i.addSavedRoot(r, dr)
	return nil
}

// Close the Unpack, rejecting all saved objects that
// will not be used
func (u *Unpack) Close() (err error) {
	for key, ui := range u.m {
		if ui.inc > 0 {
			if _, err = u.c.Inc(key, -ui.inc); err != nil {
				return
			}
		}
	}
	u.m = nil
	return
}
