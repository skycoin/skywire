// Package pqbinding pkg/pqbinding/chain.go c0-com-crypto
//
// A chain is a key's inception binding and every rebind since. Its first
// binding gives the node's ID, which a rebind does not change, as in KERI
// (docs/design/pq-identity.md §3 and §5).
package pqbinding

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/cipher"
)

// ChainFormat is the first byte of a chain's binary form.
const ChainFormat byte = 1

var (
	// ErrChainEmpty is returned for a chain with no inception binding.
	ErrChainEmpty = errors.New("pq chain has no inception binding")
	// ErrChainID is returned when the inception binding does not hash to the ID.
	ErrChainID = errors.New("pq chain inception binding does not hash to the ID")
	// ErrChainEncoding is returned for a malformed binary chain.
	ErrChainEncoding = errors.New("pq chain encoding is malformed")
)

// Chain is a key's inception binding and the rebinds that followed, oldest first.
type Chain struct {
	Inception *Binding  `json:"inception"`
	Rebinds   []*Rebind `json:"rebinds"`
}

// ID is the node's ID, the ID of the inception binding.
func (c *Chain) ID() ID { return c.Inception.ID() }

// Current returns the binding the last rebind installed, or the inception
// binding when there was no rebind.
func (c *Chain) Current() *Binding {
	if len(c.Rebinds) == 0 {
		return c.Inception
	}
	return c.Rebinds[len(c.Rebinds)-1].Binding
}

// Verify checks that the inception binding hashes to id and verifies, and that
// each rebind may replace the binding before it.
func (c *Chain) Verify(id ID) error {
	if c == nil || c.Inception == nil {
		return ErrChainEmpty
	}
	if c.Inception.ID() != id {
		return ErrChainID
	}
	if err := c.Inception.Verify(); err != nil {
		return fmt.Errorf("pq chain inception binding: %w", err)
	}
	prev := c.Inception
	for i, r := range c.Rebinds {
		if r == nil {
			return fmt.Errorf("pq chain rebind %d: %w", i+1, ErrChainEncoding)
		}
		if err := r.Verify(prev); err != nil {
			return fmt.Errorf("pq chain rebind %d: %w", i+1, err)
		}
		prev = r.Binding
	}
	return nil
}

// bindingSize is the binary size of a binding: its signed content and both signatures.
func bindingSize() int {
	return len(Label) + len(cipher.PubKey{}) + MLKEMKeySize + MLDSAKeySize + 1 + len(Digest{}) +
		len(cipher.Sig{}) + MLDSASignatureSize
}

// MarshalBinary encodes the chain compactly for a handshake: the format byte,
// the inception binding, the number of rebinds as a uvarint, then each rebind
// as its binding, recovery algorithm, recovery key and recovery signature. A
// rebind's replaced hash is left out, since it is the hash of the binding
// before it. Every field has a fixed size for the label.
func (c *Chain) MarshalBinary() ([]byte, error) {
	if c.Inception == nil {
		return nil, ErrChainEmpty
	}
	size := 1 + bindingSize() + binary.MaxVarintLen64 +
		len(c.Rebinds)*(bindingSize()+1+RecoveryKeySize+RecoverySignatureSize)
	out := make([]byte, 0, size)
	out = append(out, ChainFormat)
	var err error
	if out, err = bindingAppend(out, c.Inception); err != nil {
		return nil, err
	}
	out = binary.AppendUvarint(out, uint64(len(c.Rebinds)))
	for _, r := range c.Rebinds {
		if r == nil || r.Binding == nil {
			return nil, ErrChainEncoding
		}
		if out, err = bindingAppend(out, r.Binding); err != nil {
			return nil, err
		}
		if len(r.RecoveryKey) != RecoveryKeySize || len(r.RecoverySignature) != RecoverySignatureSize {
			return nil, ErrChainEncoding
		}
		out = append(out, byte(r.RecoveryAlgorithm))
		out = append(out, r.RecoveryKey...)
		out = append(out, r.RecoverySignature...)
	}
	return out, nil
}

func bindingAppend(out []byte, b *Binding) ([]byte, error) {
	if b.Label != Label || len(b.MLKEMKey) != MLKEMKeySize || len(b.MLDSAKey) != MLDSAKeySize ||
		len(b.MLDSASignature) != MLDSASignatureSize {
		return nil, ErrChainEncoding
	}
	out = append(out, b.signedBytes()...)
	out = append(out, b.Signature[:]...)
	return append(out, b.MLDSASignature...), nil
}

// UnmarshalBinary decodes a chain made by MarshalBinary. It does not verify
// the chain.
func (c *Chain) UnmarshalBinary(data []byte) error {
	r := chainReader{data: data}
	if r.byte() != ChainFormat {
		return ErrChainEncoding
	}
	inception := r.binding()
	n := r.uvarint()
	if r.err != nil || n > uint64(len(r.data)) {
		return ErrChainEncoding
	}
	rebinds := make([]*Rebind, 0, n)
	prev := inception
	for range n {
		next := r.binding()
		alg := RecoveryAlgorithm(r.byte())
		key := r.bytes(RecoveryKeySize)
		sig := r.bytes(RecoverySignatureSize)
		if r.err != nil {
			return ErrChainEncoding
		}
		rebinds = append(rebinds, &Rebind{
			Binding:           next,
			Replaced:          prev.ContentHash(),
			RecoveryAlgorithm: alg,
			RecoveryKey:       key,
			RecoverySignature: sig,
		})
		prev = next
	}
	if r.err != nil || len(r.data) != 0 {
		return ErrChainEncoding
	}
	c.Inception, c.Rebinds = inception, rebinds
	return nil
}

// chainReader reads fixed-size fields and remembers the first short read.
type chainReader struct {
	data []byte
	err  error
}

func (r *chainReader) bytes(n int) []byte {
	if r.err != nil || len(r.data) < n {
		r.err = ErrChainEncoding
		return nil
	}
	out := make([]byte, n)
	copy(out, r.data[:n])
	r.data = r.data[n:]
	return out
}

func (r *chainReader) byte() byte {
	b := r.bytes(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *chainReader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	n, size := binary.Uvarint(r.data)
	if size <= 0 {
		r.err = ErrChainEncoding
		return 0
	}
	r.data = r.data[size:]
	return n
}

func (r *chainReader) binding() *Binding {
	b := &Binding{}
	if string(r.bytes(len(Label))) != Label {
		r.err = ErrChainEncoding
		return b
	}
	b.Label = Label
	copy(b.PK[:], r.bytes(len(b.PK)))
	b.MLKEMKey = r.bytes(MLKEMKeySize)
	b.MLDSAKey = r.bytes(MLDSAKeySize)
	b.RecoveryAlgorithm = RecoveryAlgorithm(r.byte())
	copy(b.RecoveryDigest[:], r.bytes(len(b.RecoveryDigest)))
	copy(b.Signature[:], r.bytes(len(b.Signature)))
	b.MLDSASignature = r.bytes(MLDSASignatureSize)
	return b
}
