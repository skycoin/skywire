// Package cxoutils pkg/cxo/cxoutils/cxoutils.go c2-net-cxo
//
// Removes old Root objects and ownerless (rc==0) objects, which CXO never removes itself.
package cxoutils

import (
	"errors"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
)

// RemoveRootObjects keeps the newest keepLast Roots of every head of every feed. Call it
// periodically.
func RemoveRootObjects(c *skyobject.Container, keepLast int) (failed error) {

	for _, pk := range c.Feeds() {

		heads, err := c.Heads(pk)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}

		for _, nonce := range heads {
			// List stored seqs rather than walking down to zero, which cost TPD a third of its CPU.
			// Holes must not end the sweep.
			seqs, err := c.RootSeqs(pk, nonce)
			if err != nil {
				continue // head gone since Heads — not a real error
			}
			if keepLast < 0 {
				keepLast = 0
			}
			if len(seqs) <= keepLast {
				continue
			}
			for _, seq := range seqs[:len(seqs)-keepLast] {
				if err := c.DelRoot(pk, nonce, seq); err != nil && err != data.ErrNotFound {
					failed = errors.Join(failed, err)
					break // the other feeds are cleaned all the same
				}
			}

		} // head loop

	} // feed loop

	return failed
}

// RemoveObjects deletes uncached rc==0 objects. Snapshot the cached keys first, since
// calling Cached inside IterateDel inverts lock order with Cache.Set and deadlocks.
func RemoveObjects(c *skyobject.Container) (err error) {

	cached := c.CachedKeys()
	var db = c.DB().CXDS()

	err = db.IterateDel(
		func(key cipher.SHA256, rc uint32, _ []byte) (bool, error) {
			if rc != 0 {
				return false, nil
			}
			// Skip cached keys on purpose, an in-flight fill may need them. Objects held by a hung
			// fill are freed after MaxFillingTime (#3562). Do not delete cached keys.
			_, ok := cached[key]
			return !ok, nil
		})

	return
}

// RemoveObjects could support "down to" threshold or timeout-based cleanup.
