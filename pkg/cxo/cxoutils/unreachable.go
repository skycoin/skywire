// Package cxoutils pkg/cxo/cxoutils/unreachable.go c2-net-cxo
package cxoutils

import (
	"errors"
	"fmt"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
)

// unreachableBatch is how many objects one delete transaction removes, so a
// store with millions of orphans is never cleared in a single transaction.
var unreachableBatch = 100000

// RemoveUnreachable deletes every object that no stored Root reaches,
// whatever its reference count. Reference counts can stay above zero for
// objects nothing references, and RemoveObjects then never frees them. It
// must run while nothing publishes or fills, and it removes nothing when a
// stored Root cannot be walked in full.
func RemoveUnreachable(c *skyobject.Container) (removed, volume int, err error) {
	reach := map[cipher.SHA256]struct{}{}
	for _, pk := range c.Feeds() {
		heads, herr := c.Heads(pk)
		if herr != nil {
			continue
		}
		for _, nonce := range heads {
			roots, serr := storedRoots(c, pk, nonce)
			if serr != nil {
				return 0, 0, fmt.Errorf("list the roots of %s: %w", pk.Hex(), serr)
			}
			for _, h := range roots {
				r, rerr := c.RootByHash(h)
				if errors.Is(rerr, data.ErrNotFound) {
					continue // a Root without its object reaches nothing
				}
				if rerr != nil {
					return 0, 0, fmt.Errorf("root %s of %s: %w", h.Hex()[:16], pk.Hex(), rerr)
				}
				werr := c.Walk(r, func(h cipher.SHA256, _ int) (bool, error) {
					// Roots of a feed share most of their tree: what is marked
					// already had everything below it marked on that visit.
					if _, seen := reach[h]; seen {
						return false, nil
					}
					reach[h] = struct{}{}
					return true, nil
				})
				if werr != nil {
					return 0, 0, fmt.Errorf("walk root %s of %s: %w", h.Hex()[:16], pk.Hex(), werr)
				}
			}
		}
	}

	db := c.DB().CXDS()
	for {
		var batch []cipher.SHA256
		ierr := db.Iterate(func(k cipher.SHA256, _ uint32, v []byte) error {
			if _, ok := reach[k]; ok {
				return nil
			}
			batch = append(batch, k)
			volume += len(v)
			if len(batch) == unreachableBatch {
				return data.ErrStopIteration
			}
			return nil
		})
		if ierr != nil && ierr != data.ErrStopIteration {
			return removed, volume, ierr
		}
		if len(batch) == 0 {
			return removed, volume, nil
		}
		if err := db.RunBatch(func(s data.CXDS) error {
			for _, k := range batch {
				if err := s.Del(k); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return removed, volume, err
		}
		removed += len(batch)
	}
}

// RefcountsRaise raises each reachable object's stored count to its references, which
// a killed run left too low (counts are written late). RemoveUnreachable frees any surplus.
func RefcountsRaise(c *skyobject.Container) (raised int, err error) {
	refs := map[cipher.SHA256]uint32{}
	for _, pk := range c.Feeds() {
		heads, herr := c.Heads(pk)
		if herr != nil {
			continue
		}
		for _, nonce := range heads {
			roots, serr := storedRoots(c, pk, nonce)
			if serr != nil && err == nil {
				err = fmt.Errorf("list the roots of %s: %w", pk.Hex(), serr)
			}
			for _, h := range roots {
				r, rerr := c.RootByHash(h)
				if rerr != nil {
					if !errors.Is(rerr, data.ErrNotFound) && err == nil {
						err = fmt.Errorf("root %s of %s: %w", h.Hex()[:16], pk.Hex(), rerr)
					}
					continue
				}
				werr := c.Walk(r, func(h cipher.SHA256, _ int) (bool, error) {
					if h == (cipher.SHA256{}) {
						return false, nil
					}
					_, seen := refs[h]
					refs[h]++
					return !seen, nil
				})
				if werr != nil && err == nil {
					err = fmt.Errorf("walk root %s of %s: %w", h.Hex()[:16], pk.Hex(), werr)
				}
			}
		}
	}

	type raise struct {
		key cipher.SHA256
		by  int
	}
	var low []raise
	db := c.DB().CXDS()
	if ierr := db.Iterate(func(k cipher.SHA256, rc uint32, _ []byte) error {
		if want := refs[k]; rc < want {
			low = append(low, raise{k, int(want - rc)})
		}
		return nil
	}); ierr != nil {
		return 0, ierr
	}
	for start := 0; start < len(low); start += unreachableBatch {
		batch := low[start:min(start+unreachableBatch, len(low))]
		if berr := db.RunBatch(func(s data.CXDS) error {
			for _, l := range batch {
				if _, ierr := s.Inc(l.key, l.by); ierr != nil {
					return ierr
				}
			}
			return nil
		}); berr != nil {
			return raised, berr
		}
		raised += len(batch)
	}
	return raised, err
}

func storedRoots(c *skyobject.Container, pk cipher.PubKey, nonce uint64) (out []cipher.SHA256, err error) {
	err = c.DB().IdxDB().Tx(func(fs data.Feeds) error {
		hs, err := fs.Heads(pk)
		if err != nil {
			return err
		}
		rs, err := hs.Roots(nonce)
		if err != nil {
			return err
		}
		return rs.Ascend(func(r *data.Root) error {
			out = append(out, r.Hash)
			return nil
		})
	})
	if errors.Is(err, data.ErrNoSuchHead) || errors.Is(err, data.ErrNoSuchFeed) {
		return nil, nil // gone since it was listed
	}
	return out, err
}
