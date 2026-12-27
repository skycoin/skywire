// Package skyobject pkg/cxo/skyobject/preview.go c2-net-cxo
package skyobject

import (
	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// pack for feed preview

// Getter gets an object that is not in the DB, for Preview. It must make sure the value
// matches the hash.
type Getter interface {
	Get(key cipher.SHA256) (val []byte, err error)
}

// Preview implements registry.Pack to preview feeds in the node package. It reads objects
// from the DB and requests the missing ones from the Getter.
type Preview struct {
	m map[cipher.SHA256][]byte // hash -> value (kept in memory for preview lifetime)
	g Getter                   // get from remote peer
	r *registry.Root           // root for Preview
	c *Container               //nolint:unused // back reference to access DB and get Registry

	*Pack // with Registry
}

// Root of the Preview
func (p *Preview) Root() (r *registry.Root) {
	return p.r
}

// Get from DB or from remote peer
func (p *Preview) Get(key cipher.SHA256) (val []byte, err error) {

	// check out map first
	var ok bool
	if val, ok = p.m[key]; ok {
		return // alrady received
	}

	// A local hit is authoritative, so return it without asking the remote getter.
	if val, err = p.Pack.Get(key); err == nil {
		return // local hit
	} else if err != data.ErrNotFound {
		return // db failure
	}

	// not found locally — ask the peer

	if val, err = p.g.Get(key); err == nil {
		p.m[key] = val // save in the map
	}

	return
}

// Preview creates a Preview from a Getter and a Root, for feed preview in the node package.
// It can block in the Getter and fails if the Registry cannot be obtained.
func (c *Container) Preview(
	r *registry.Root, // : root to preview
	g Getter, //         : getter to get objects from remote peer
) (
	pack *Preview, //    : pack for previewing
	err error, //        : error
) {

	pack = new(Preview)

	pack.r = r
	pack.g = g
	pack.m = make(map[cipher.SHA256][]byte)

	var reg *registry.Registry
	if reg, err = c.Registry(r.Reg); err != nil {

		if err != data.ErrNotFound {
			return pack, err // DB failure
		}

		// not found, let's get it using the Getter

		var val []byte
		if val, err = g.Get(cipher.SHA256(r.Reg)); err != nil {
			return pack, err // can't receive
		}

		if reg, err = registry.DecodeRegistry(val); err != nil {
			return pack, err // invalid data received
		}

		// got it, let's continue

	}

	pack.Pack = c.getPack(reg)

	return pack, err

}
