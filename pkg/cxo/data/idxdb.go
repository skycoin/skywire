// Package data pkg/cxo/data/idxdb.go c2-net-cxo
package data

import (
	"github.com/skycoin/skycoin/src/cipher"
)

// An IterateFeedsFunc represents function for
// iterating over all feeds IdxDB contains
type IterateFeedsFunc func(cipher.PubKey) error

// A Feeds represents bucket of feeds
type Feeds interface {
	// Add feed. Adding a feed twice or
	// more times does nothing
	Add(pk cipher.PubKey) (err error)
	// Del removes a feed with all heads and Roots, or returns ErrNoSuchFeed.
	Del(pk cipher.PubKey) (err error)

	// Iterate walks all feeds and passes errors through, except ErrStopIteration which
	// becomes nil. The function may mutate the IdxDB.
	Iterate(iterateFunc IterateFeedsFunc) (err error)
	// Has returns true if the IdxDB contains
	// feed with given public key
	Has(pk cipher.PubKey) (ok bool, err error)

	// Heads of feed. It returns ErrNoSuchFeed
	// if given feed doesn't exist
	Heads(pk cipher.PubKey) (hs Heads, err error)

	// Len is number of feeds stroed
	Len() (length int)
}

// An IterateHeadsFunc used to iterate over
// heads of a feed
type IterateHeadsFunc func(nonce uint64) (err error)

// A Heads represents all heads of a feed
type Heads interface {
	// Roots returns the Roots of head nonce, or ErrNoSuchHead.
	Roots(nonce uint64) (rs Roots, err error)
	// Add adds a head with the nonce and does nothing if it exists.
	Add(nonce uint64) (rs Roots, err error)
	// Del deletes a head and all its Roots, or returns ErrNoSuchHead.
	Del(nonce uint64) (err error)
	// Has returns true if a head with given
	// nonce exits in the CXDS
	Has(nonce uint64) (ok bool, err error)
	// Iterate over all heads
	Iterate(iterateFunc IterateHeadsFunc) (err error)

	// Len is number of heads stored
	Len() (length int)
}

// An IterateRootsFunc represents function for
// iterating over all Root objects of a feed
type IterateRootsFunc func(r *Root) (err error)

// Roots is a bucket of Root objects ordered by ascending seq.
type Roots interface {
	// Ascend iterates Roots in ascending order until ErrStopIteration, passing other errors
	// through. It does not update access time.
	Ascend(iterateFunc IterateRootsFunc) (err error)
	// Descend is Ascend in descending order.
	Descend(iterateFunc IterateRootsFunc) (err error)

	// Set adds a Root or touches an existing one. It modifies r, filling Create and Access
	// from the saved Root, and sets the saved Access to now.
	Set(r *Root) (err error)

	// Del Root by seq number. The Del never returns
	// ErrNotFound if Root doesn't exist
	Del(seq uint64) (err error)

	// Get Root by seq number
	Get(seq uint64) (r *Root, err error)

	// Has the Roots Root with given seq?
	Has(seq uint64) (ok bool, err error)

	// Len is number of Root objects stored
	Len() (length int)
}

// IdxDB is the database of feeds and their Root meta information. It returns ErrNotFound,
// ErrNoSuchFeed, ErrNoSuchHead and ErrStopIteration.
type IdxDB interface {
	Tx(func(Feeds) error) error // transaction
	Close() error               // close the IdxDB
}
