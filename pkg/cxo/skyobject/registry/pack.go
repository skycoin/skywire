// Package registry pkg/cxo/skyobject/registry/pack.go c2-net-cxo
package registry

import (
	"reflect"
	"sync"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
)

// Flags of unpacking
type Flags int

// common Flags
const (

	// HashTableIndex enables a hash index inside the Refs, stored on first access. Keep few
	// elements per hash, blank ones included, since some operations are O(m) in duplicates.
	HashTableIndex Flags = 1 << iota
	// EntireRefs forces the Refs to be unpacked entirely instead of loaded lazily. The Refs
	// stores it like HashTableIndex.
	EntireRefs
	// LazyUpdating stops the Refs updating branch hashes on every change. Call
	// (*Refs).Rebuild() afterwards to get an actual Refs hash.
	LazyUpdating

	// It does not update the hash, which needs encoding and SHA256, but it updates the length.

)

// Degree is the degree of a Refs, stored as uint32, so it lies between 2 and max int32. It
// is configured by skyobject, see skyobject.Config and skyobject.MerkleDegree.
type Degree int

// MaxDegree limits the degree, because a node could publish a Refs with a huge degree and
// drain the RAM of every node that receives it.
const MaxDegree Degree = 1024

// MaxDegree must not be greater than max int32.

// Validate the Degree
func (d Degree) Validate() (err error) {
	if d < 2 || d > MaxDegree {
		err = ErrInvalidDegree
	}
	return
}

// A Pack represents ...
type Pack interface {
	Registry() *Registry // related registry

	Get(key cipher.SHA256) (val []byte, err error) // get value by key
	Set(key cipher.SHA256, val []byte) (err error) // set k-v pair
	Add(val []byte) (key cipher.SHA256, err error) // set+calculate hash

	// A Refs will panic if the Pack returns invalid Degree

	Degree() Degree                      // default degree for new Refs
	SetDegree(degree Degree) (err error) // chagne the default degree

	Flags() Flags     // flags of the Pack
	AddFlags(Flags)   // add given Flags to internal (OR)
	ClearFlags(Flags) // clear given Flags from internal (AND NOT)
}

// get by hash from the Pack and deocde to given pointer (obj)
func get(
	pack Pack, //          : pack to get from
	hash cipher.SHA256, // : hash of the object
	obj any, //    : pointer to object
) (
	err error, //          : getting or decoding error
) {

	var val []byte

	if val, err = pack.Get(hash); err != nil {
		return
	}

	_, err = decode(val, obj)

	return
}

// byteSlices caches, per type, whether decoding it can leave a byte slice
// pointing into the input.
var byteSlices sync.Map // reflect.Type -> bool

// decode decodes val into obj. val is shared with the cache, so it avoids a copy only when
// obj has no byte slice field that could point into it.
func decode(val []byte, obj any) (uint64, error) {
	t := reflect.TypeOf(obj)
	if t == nil || t.Kind() != reflect.Pointer {
		return encoder.DeserializeRaw(val, obj)
	}
	t = t.Elem()
	shares, ok := byteSlices.Load(t)
	if !ok {
		shares, _ = byteSlices.LoadOrStore(t, hasByteSlice(t, map[reflect.Type]bool{}))
	}
	if shares.(bool) {
		return encoder.DeserializeRaw(val, obj)
	}
	return encoder.DeserializeRawNoCopy(val, obj)
}

func hasByteSlice(t reflect.Type, seen map[reflect.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Slice:
		if k := t.Elem().Kind(); k == reflect.Uint8 || k == reflect.Int8 {
			return true
		}
		return hasByteSlice(t.Elem(), seen)
	case reflect.Array, reflect.Pointer:
		return hasByteSlice(t.Elem(), seen)
	case reflect.Map:
		return hasByteSlice(t.Key(), seen) || hasByteSlice(t.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if hasByteSlice(t.Field(i).Type, seen) {
				return true
			}
		}
		return false
	case reflect.Interface:
		return true
	}
	return false
}
