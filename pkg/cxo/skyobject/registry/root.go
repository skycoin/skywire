// Package registry pkg/cxo/skyobject/registry/root.go c2-net-cxo
package registry

import (
	"fmt"
	"strconv"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
)

// A Root represents root object of a feed
type Root struct {
	Refs []Dynamic // main branches

	Descriptor []byte // decriptor of the Root

	Reg RegistryRef // registry of the Root

	Pub   cipher.PubKey // feed of the Root
	Nonce uint64        // head of the feed

	Seq  uint64 // seq number
	Time int64  // timestamp (unix nano)

	// Both Sig and Hash are not parts of
	// a Root. But they used everywerer

	Sig  cipher.Sig    `enc:"-"` // signature
	Hash cipher.SHA256 `enc:"-"` // hash of this encoded Root

	// Prev is the hash of the previous Root, blank if Seq is zero, the first in the chain.
	Prev cipher.SHA256

	// Full means this machine has collected the Root. It is local and not part of the Root.
	Full bool `enc:"-"`
}

// Encode the Root
func (r *Root) Encode() []byte {
	return encoder.Serialize(r)
}

// Short returns "pub_key/nonce/seq" with 7 key characters and 4 nonce digits, so two nonces
// can look equal. Use String in critical parts and for debugging.
func (r *Root) Short() string {

	var short = strconv.FormatUint(r.Nonce, 10) // short nonce

	if len(short) > 4 {
		short = short[:4]
	}

	return fmt.Sprintf("%s/%s/%d",
		r.Pub.Hex(),
		short,
		r.Seq)
}

// String returns "pub_key/nonce/seq:hash" with the full hex public key and the hash cut to
// 7 characters.
func (r *Root) String() string {
	return fmt.Sprintf("%s/%d/%d:%s",
		r.Pub.Hex(),
		r.Nonce,
		r.Seq,
		r.Hash.Hex()[:7])
}

// DecodeRoot decodes and encoded Root object
func DecodeRoot(val []byte) (r *Root, err error) {
	r = new(Root)
	if _, err = encoder.DeserializeRaw(val, r); err != nil {
		r = nil
	}
	return
}

// Walk calls (*Dynamic).Walk for every Dynamic in Refs, never with the Root or Registry
// hash. The pack must already have the related registry.
func (r *Root) Walk(pack Pack, walkFunc WalkFunc) (err error) {

	for _, dr := range r.Refs {
		if err = dr.Walk(pack, walkFunc); err != nil {
			if err == ErrStopIteration {
				err = nil
			}
			return
		}
	}

	return

}
