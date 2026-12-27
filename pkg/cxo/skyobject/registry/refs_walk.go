// Package registry pkg/cxo/skyobject/registry/refs_walk.go c2-net-cxo
package registry

import (
	"github.com/skycoin/skycoin/src/cipher"
)

// WalkFunc walks hashes, internal Refs ones included, before they are fetched. It sets
// deeper to descend (depth 0 is a user value), and ErrStopIteration stops without error.
type WalkFunc func(
	hash cipher.SHA256, //        : hash of current element (or Refs-node)
	depth int, //                 : depth is zero for elements
) (
	deepper bool, //              : go deepper
	err error, //                 : an error
)

// walk if the Refs is blank
func (r *Refs) walkBlank(walkFunc WalkFunc) (err error) {
	// the depth can't be zero
	if _, err = walkFunc(r.Hash, 1); err == ErrStopIteration {
		err = nil
	}
	return // done
}

// Walk walks the Refs tree from the root. sch is the element schema, needed to walk into
// elements. A blank Refs is not initialized, but HashTableIndex or EntireRefs load it all.
func (r *Refs) Walk(
	pack Pack, //             : pack to save and load
	sch Schema, //            : schema of elements of the Refs
	walkFunc WalkFunc, //     : the function
) (
	err error, //             : an error
) {

	if walkFunc == nil {
		panic("walkFunc is nil") // for developers
	}

	var resetRequired bool

	defer func() {
		if resetRequired == true { //nolint:staticcheck
			if err != nil {
				r.Reset() //nolint:errcheck,gosec // ignore the error (can't happen)
			} else {
				err = r.Reset()
			}
		}
	}()

	if r.Hash == (cipher.SHA256{}) {

		if r.refsNode != nil && r.mods&loadedMod != 0 {

			// The Refs is initialized, so update any node hashes that are not yet actual.

			if err = r.walkUpdating(pack); err != nil {
				return err // an error
			}

			if r.Hash == (cipher.SHA256{}) {
				// So, the Refs is initialized and updated and still blank
				return r.walkBlank(walkFunc)
			}

			// else -> the Refs already initialized, let's walk

		} else {

			// A blank Refs must not be initialized. Its only hash is the blank one, so just call the
			// func.
			return r.walkBlank(walkFunc)

		}

	} else if r.refsNode == nil {

		// the Refs is not initialized

		resetRequired = true // reset it after

		// and initialize
		if err = r.initialize(pack); err != nil {
			return err
		}

	}

	// ok, let's walk
	var deepper bool

	// starting from Root (depth + 1 for the root)
	if deepper, err = walkFunc(r.Hash, r.depth+1); err != nil {
		if err == ErrStopIteration {
			err = nil
		}
		return err
	} else if deepper == false { //nolint:staticcheck
		return err // done
	}

	// walk from nodes
	err = r.walkNode(pack, sch, r.refsNode, r.depth, walkFunc)

	if err == ErrStopIteration {
		err = nil
	}

	return err

}

func (r *Refs) walkNode(
	pack Pack, //             : pack to load
	sch Schema, //            : schema of elements
	rn *refsNode, //          : the node
	depth int, //             : depth of the node
	walkFunc WalkFunc, //     : the function
) (
	err error, //             : an error
) {

	var deepper bool

	if depth == 0 {

		// the deepper ignored

		for _, leaf := range rn.leafs {

			if deepper, err = walkFunc(leaf.Hash, depth); err != nil {

				if err == ErrStopIteration {
					err = nil
				}
				return err

			} else if deepper == true { //nolint:staticcheck

				err = walkSchemaHash(pack, sch, leaf.Hash, walkFunc)

				if err != nil {
					if err == ErrStopIteration {
						err = nil
					}
					return err
				}

			}

		}

	}

	// else if depth > 0 -> { branches }

	for _, br := range rn.branches {

		// br has a hash but may not be loaded. The func gets this node's depth, since a branch may
		// contain leafs.

		if deepper, err = walkFunc(br.hash, depth); err != nil {
			if err == ErrStopIteration {
				err = nil
			}
			return err
		} else if deepper == false { //nolint:staticcheck
			continue // let's look at the next brnahc
		}

		// ok, let's load the branch if need and walk through it

		if err = r.loadNodeIfNeed(pack, br, depth-1); err != nil {
			return err
		}

		if err = r.walkNode(pack, sch, br, depth-1, walkFunc); err != nil {
			if err == ErrStopIteration {
				err = nil
			}
			return err
		}

		// continue

	}

	return err

}
