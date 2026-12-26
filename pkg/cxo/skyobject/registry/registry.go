// Package registry pkg/cxo/skyobject/registry/registry.go c2-net-cxo
package registry

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
)

// Tag is name of struct tag the skyobject package use to determine
// schema of a struct field if the field is reference
const Tag = "skyobject"

// A Registry represents types registry
type Registry struct {
	done bool //nolint:unused // stop registration and use

	ref RegistryRef // reference to the registry

	reg map[string]Schema    // by name
	srf map[SchemaRef]Schema // by reference (for Dynamic references)

	// local (inversed tn of Reg for unpacking directly to reflect.Type)
	nt map[string]reflect.Type // registered name -> reflect.Type
	tn map[reflect.Type]string // reflect.Type -> regitered name
}

// create registry without nt map
func newRegistry() (r *Registry) {
	r = new(Registry)
	r.reg = make(map[string]Schema)
	r.srf = make(map[SchemaRef]Schema)
	return
}

// DecodeRegistry decodes an encoded Registry
func DecodeRegistry(b []byte) (r *Registry, err error) {

	var (
		res = registryEntities{}
		s   Schema
	)

	if _, err = encoder.DeserializeRaw(b, &res); err != nil {
		return
	}

	r = newRegistry()

	for _, re := range res {
		if s, err = decodeSchema(re.Schema, 0); err != nil {
			return nil, err
		}
		r.reg[re.Name] = s
		r.srf[s.Reference()] = s
	}

	// The registry comes from a peer, so a bad one is an error and not a panic.
	if err = r.finialize(); err != nil {
		return nil, err
	}
	return r, nil
}

// Limits on the schemas of a registry: how deep they nest, and how many schemas
// one of them holds with everything below it repeated, as its encoding does.
const (
	schemaMaxDepth  = 64
	schemaMaxWeight = 1 << 14
)

// schemaCheck refuses a schema that is too large, or that contains itself without
// a reference in between. weights holds the results, 0 for one being looked at.
func schemaCheck(s Schema, weights map[Schema]int, depth int) (weight int, err error) {
	if s.Referential() {
		return 1, nil
	}
	if w, ok := weights[s]; ok {
		if w == 0 {
			return 0, fmt.Errorf("schema %q contains itself", s.Name())
		}
		return w, nil
	}
	if depth > schemaMaxDepth {
		return 0, ErrInvalidEncodedSchema
	}
	weights[s] = 0
	parts := make([]Schema, 0, len(s.Fields()))
	switch s.Kind() {
	case reflect.Array, reflect.Slice:
		parts = append(parts, s.Elem())
	case reflect.Struct:
		for _, f := range s.Fields() {
			parts = append(parts, f.Schema())
		}
	}
	weight = 1
	for _, part := range parts {
		w, err := schemaCheck(part, weights, depth+1)
		if err != nil {
			return 0, err
		}
		if weight += w; weight > schemaMaxWeight {
			return 0, ErrInvalidEncodedSchema
		}
	}
	weights[s] = weight
	return weight, nil
}

// NewRegistry creates filled up Registry using provided
// function. For example
//
//	reg := skyobject.NewRegistry(func(t *skyobject.Reg) {
//	    t.Register("cxo.User", User{})
//	    t.Register("cxo.Group", Group{})
//	    t.Register("cxo.Any", Any{})
//	})
func NewRegistry(cl func(t *Reg)) (r *Registry) {

	var reg = newReg()
	cl(reg)

	r = newRegistry()
	r.nt = make(map[string]reflect.Type)

	r.register(reg)
	if err := r.finialize(); err != nil {
		panic(err)
	}

	return
}

// Encode registry to send
func (r *Registry) Encode() []byte {

	if len(r.reg) == 0 {
		return encoder.Serialize(registryEntities{}) // empty
	}

	var ent = make(registryEntities, 0, len(r.reg))
	for name, sch := range r.reg {
		ent = append(ent, registryEntity{name, sch.Encode()})
	}

	sort.Sort(ent)

	return encoder.Serialize(ent)
}

// Reference of the Registry
func (r *Registry) Reference() RegistryRef {
	return r.ref
}

// SchemaByReference returns Schema by SchemaRef that is obvious.
func (r *Registry) SchemaByReference(sr SchemaRef) (s Schema, err error) {
	var ok bool
	if s, ok = r.srf[sr]; !ok {
		err = fmt.Errorf("missng schema %q", sr.String())
	}
	return
}

// SchemaByName returns schema by name or "missing schema" error
func (r *Registry) SchemaByName(name string) (Schema, error) {
	return r.schemaByName(name)
}

// Types returns Types of the Registry. If this registry creaded using
// DecodeRegistry (received from network) then result will not
// be valid (empty maps). The Types used to pack/unpack CX objects
// directly from and to golang values. You should not modify the
// maps of the Types
func (r *Registry) Types() (ts *Types) {
	ts = new(Types)
	ts.Direct = r.nt
	ts.Inverse = r.tn
	return
}

// range over registered types, and create schemas
func (r *Registry) register(reg *Reg) {

	r.tn = reg.tn // keep the map

	for typ, name := range reg.tn {
		r.nt[name] = typ // build r.nt by the reg.tn
		s := reg.getSchema(typ)
		// only named structures
		if !s.Registered() {
			panic("can't register type: " + typ.Name())
		}
		r.reg[name] = s // store: name -> Scehma
	}

}

// set proper references for schemas that has references to
// another schemas, such as arrays, slices and structs
func (r *Registry) fillSchema(s Schema, filled map[Schema]struct{}) (err error) {
	if _, ok := filled[s]; ok {
		return nil // already
	}
	filled[s] = struct{}{} // filling
	if s.Referential() {
		switch s.ReferenceType() {
		case ReferenceTypeSingle, ReferenceTypeSlice:
			x := s.(*referenceSchema)
			x.elem, err = r.schemaByName(x.elem.Name())
			if err != nil {
				return err
			}
			return r.fillSchema(x.elem, filled)
		case ReferenceTypeDynamic:
			// do nothing
		default:
			return ErrInvalidEncodedSchema
		}
		return nil
	}
	switch s.Kind() {
	case reflect.Array:
		x := s.(*arraySchema)
		if s.Elem().Registered() {
			x.elem, err = r.schemaByName(s.Elem().Name())
			if err != nil {
				return err
			}
		}
		return r.fillSchema(x.elem, filled)
	case reflect.Slice:
		x := s.(*sliceSchema)
		if s.Elem().Registered() {
			x.elem, err = r.schemaByName(s.Elem().Name())
			if err != nil {
				return err
			}
		}
		return r.fillSchema(x.elem, filled)
	case reflect.Struct:
		for i, f := range s.Fields() {
			x := f.(*field)
			if fs := f.Schema(); fs.Registered() {
				x.schema, err = r.schemaByName(fs.Name())
				if err != nil {
					return err
				}
			}
			if err = r.fillSchema(x.schema, filled); err != nil {
				return err
			}
			s.(*structSchema).fields[i] = x
		}
	}
	return nil
}

func (r *Registry) schemaByName(name string) (s Schema, err error) {
	var ok bool
	if s, ok = r.reg[name]; !ok {
		err = fmt.Errorf("missing schema %q", name)
	}
	return
}

func (r *Registry) finialize() error {
	filled := make(map[Schema]struct{})
	for _, sch := range r.reg {
		if err := r.fillSchema(sch, filled); err != nil {
			return err
		}
	}

	weights := make(map[Schema]int)
	for _, sch := range r.reg {
		if _, err := schemaCheck(sch, weights, 0); err != nil {
			return err
		}
	}

	// fill up map by SchemaRef
	for _, sch := range r.reg {
		r.srf[sch.Reference()] = sch
	}

	encoded := r.Encode()
	r.ref = RegistryRef(cipher.SumSHA256(encoded))
	return nil
}

// TagSchemaName returns schema name from given reflect.StructTag.
// E.g. it returns "User" if tag is `skyobject:"schema=User" json:"blah"`.
// It returns error if given tag doesn't contain the `skyobject:"schema=XXX"`
func TagSchemaName(tag reflect.StructTag) (sch string, err error) {
	skytag := tag.Get(Tag)
	if skytag == "" {
		err = ErrEmptySkyobjectTag
		return
	}
	for part := range strings.SplitSeq(skytag, ",") {
		if !strings.HasPrefix(part, "schema=") {
			continue
		}
		ss := strings.Split(part, "=")
		if len(ss) != 2 {
			err = fmt.Errorf("invalid schema tag: %q", part)
			return
		}
		if ss[1] == "" {
			err = fmt.Errorf("empty tag schema name: %q", part)
			return
		}
		sch = ss[1]
		return
	}
	err = fmt.Errorf("invalid skyobject tag: %q", skytag)
	return
}

func mustTagSchemaName(tag reflect.StructTag) string {
	sch, err := TagSchemaName(tag)
	if err != nil {
		panic(err)
	}
	return sch
}

func typeOf(i any) reflect.Type {
	return reflect.Indirect(reflect.ValueOf(i)).Type()
}

// decode schema

func decodeSchema(b []byte, depth int) (s Schema, err error) {
	if depth > schemaMaxDepth {
		return nil, ErrInvalidEncodedSchema
	}
	// type encodedSchema struct {
	// 	ReferenceType uint32
	// 	Kind   uint32
	// 	Name   []byte
	// 	Len    uint32
	// 	Fields [][]byte
	// 	Elem   []byte // encoded schema
	// }
	//
	// type encodedField struct {
	// 	Name   []byte
	// 	Tag    []byte
	// 	Schema []byte
	// }

	var x encodedSchema
	if _, err = encoder.DeserializeRaw(b, &x); err != nil {
		return s, err
	}
	// is reference
	switch ReferenceType(x.ReferenceType) {
	case ReferenceTypeSingle, ReferenceTypeSlice, ReferenceTypeDynamic:
		// kind, typ, elem
		rs := referenceSchema{
			kind: kindFromWire(x.Kind),
			typ:  ReferenceType(x.ReferenceType)}
		if rs.typ != ReferenceTypeDynamic {
			if rs.elem, err = decodeSchema(x.Elem, depth+1); err != nil {
				return s, err
			}
		}
		s = &rs
		return s, err
	case ReferenceTypeNone: // not a reference
	default:
		err = ErrInvalidEncodedSchema
		return s, err
	}

	sc := schema{
		kind: kindFromWire(x.Kind),
		name: x.Name,
	}

	switch k := kindFromWire(x.Kind); k {
	case reflect.Slice:
		ss := sliceSchema{
			schema: sc}
		if ss.elem, err = decodeSchema(x.Elem, depth+1); err != nil {
			return s, err
		}
		s = &ss
	case reflect.Array:
		as := arraySchema{
			schema: sc,
			length: int(x.Len)}
		if as.elem, err = decodeSchema(x.Elem, depth+1); err != nil {
			return s, err
		}
		s = &as
	case reflect.Struct:
		ss := structSchema{
			schema: sc}
		var f Field
		for _, ef := range x.Fields {
			if f, err = decodeField(ef, depth+1); err != nil {
				return s, err
			}
			ss.fields = append(ss.fields, f)
		}
		s = &ss
	default:
		s = &sc
	}

	return s, err
}

func decodeField(b []byte, depth int) (f Field, err error) {
	var ef encodedField
	if _, err = encoder.DeserializeRaw(b, &ef); err != nil {
		return
	}
	ff := field{}
	ff.name = ef.Name
	ff.tag = ef.Tag
	if ff.schema, err = decodeSchema(ef.Schema, depth); err != nil {
		return
	}
	f = &ff
	return
}

// encode

type registryEntity struct {
	Name   string
	Schema []byte
}

type registryEntities []registryEntity

// for sort.Sort

func (r registryEntities) Len() int {
	return len(r)
}

func (r registryEntities) Less(i, j int) bool {
	return r[i].Name < r[j].Name
}

func (r registryEntities) Swap(i, j int) {
	r[i], r[j] = r[j], r[i]
}
