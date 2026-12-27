// Package registry pkg/cxo/skyobject/registry/dynamic.go c2-net-cxo
package registry

import (
	"fmt"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
)

// Dynamic is a reference to an object together with a reference to its type, much like an
// interface.
type Dynamic struct {
	Hash   cipher.SHA256 // Hash of CX object
	Schema SchemaRef     // Schema is reference to schema
}

// IsValid reports whether the Dynamic is blank, full or schema only. A reference to an
// object without a schema reference is invalid.
func (d *Dynamic) IsValid() bool {
	if d.Schema.Blank() {
		return d.Hash == (cipher.SHA256{})
	}
	return true
}

// Short string
func (d *Dynamic) Short() string {
	return fmt.Sprintf("{%s:%s}", d.Schema.Short(), d.Hash.Hex()[:7])
}

// String implements fmt.Stringer interface
func (d *Dynamic) String() string {
	return "{" + d.Schema.String() + ", " + d.Hash.Hex() + "}"
}

// Blank returns true if the Dynamic is blank
func (d *Dynamic) Blank() bool {
	return *d == Dynamic{}
}

// Value of the Dynamic. The obj argument
// must be a non-nil pointer
func (d *Dynamic) Value(
	pack Pack, //       : pack to get
	obj any, // : pointer to object to decode to
) (
	err error, //       : get or decode error
) {

	if false == d.IsValid() { //nolint:staticcheck
		return ErrInvalidDynamicReference
	}

	if true == d.Blank() { //nolint:staticcheck
		return ErrReferenceRepresentsNil
	}

	return get(pack, d.Hash, obj)
}

// SetValue replaces Dynamic.Hash, and nil makes it blank. It never checks or sets the
// schema hash.
func (d *Dynamic) SetValue(
	pack Pack, //       : pack to save
	obj any, // : an encodable object
) (
	err error, //       : saving error
) {

	if true == isNil(obj) { //nolint:staticcheck
		d.Clear()
		return
	}

	var hash cipher.SHA256
	if hash, err = pack.Add(encoder.Serialize(obj)); err != nil {
		return
	}

	d.Hash = hash

	return
}

// Clear makes the Dynamic blank, clearing both the object and schema references.
func (d *Dynamic) Clear() {
	d.Hash = cipher.SHA256{}
	d.Schema = SchemaRef{}
}

// Walk walks through the Dynamic. The walkFunc only receives object hashes, never
// SchemaRef. See WalkFunc.
func (d *Dynamic) Walk(
	pack Pack,
	walkFunc WalkFunc,
) (
	err error,
) {

	if walkFunc == nil {
		panic("walkFunc is nil") // for developers
	}

	if d.IsValid() == false { //nolint:staticcheck
		return ErrInvalidDynamicReference
	}

	var deepper bool
	if deepper, err = walkFunc(d.Hash, 0); err != nil {
		if err == ErrStopIteration {
			err = nil // suppress this error
		}
		return err
	}

	if deepper == false { //nolint:staticcheck
		return err
	}

	if d.Hash == (cipher.SHA256{}) {
		return err
	}

	var reg *Registry
	if reg = pack.Registry(); reg == nil {
		return ErrMissingRegistry
	}

	var sch Schema
	if sch, err = reg.SchemaByReference(d.Schema); err != nil {
		return err
	}

	err = walkSchemaHash(pack, sch, d.Hash, walkFunc)

	if err == ErrStopIteration {
		err = nil // suppress this error
	}

	return err
}

// Split used by the node package to fill the Dynamic.
func (d *Dynamic) Split(s Splitter) {

	if d.IsValid() == false { //nolint:staticcheck
		s.Fail(ErrInvalidDynamicReference)
		return
	}

	if d.Blank() == true { //nolint:staticcheck
		return // nothing to split
	}

	var sch, err = s.Registry().SchemaByReference(d.Schema)

	if err != nil {
		s.Fail(err)
		return
	}

	splitSchemaHash(s, sch, d.Hash)

}
