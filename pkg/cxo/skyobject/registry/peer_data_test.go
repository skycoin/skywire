package registry

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
	"github.com/stretchr/testify/require"
)

// TestDecodeRegistryBadInput: a registry comes from a peer, so none may panic.
func TestDecodeRegistryBadInput(t *testing.T) {
	kind := kindToWire
	named := func(k reflect.Kind, name string) []byte {
		return encoder.Serialize(encodedSchema{Kind: kind(k), Name: []byte(name)})
	}
	slice := func(elem []byte) []byte {
		return encoder.Serialize(encodedSchema{Kind: kind(reflect.Slice), Elem: elem})
	}
	structOf := func(name string, field []byte) []byte {
		return encoder.Serialize(encodedSchema{Kind: kind(reflect.Struct), Name: []byte(name),
			Fields: [][]byte{encoder.Serialize(encodedField{Name: []byte("F"), Schema: field})}})
	}
	deep := named(reflect.Uint8, "")
	for range 100 {
		deep = slice(deep)
	}
	for name, schema := range map[string][]byte{
		"not a schema":      {1, 2, 3},
		"unknown reference": encoder.Serialize(encodedSchema{ReferenceType: 99}),
		"missing schema":    structOf("A", named(reflect.Struct, "gone")),
		"slice of itself":   structOf("A", slice(named(reflect.Struct, "A"))),
		"contains itself":   structOf("A", named(reflect.Struct, "A")),
		"too deep":          deep,
	} {
		_, err := DecodeRegistry(encoder.Serialize(registryEntities{{"A", schema}}))
		require.Error(t, err, name)
	}
	doubled := registryEntities{{"S0", structOf("S0", named(reflect.Uint8, ""))}}
	for i := 1; i < 40; i++ {
		field := encoder.Serialize(encodedField{Name: []byte("F"),
			Schema: named(reflect.Struct, "S"+strconv.Itoa(i-1))})
		name := "S" + strconv.Itoa(i)
		doubled = append(doubled, registryEntity{name, encoder.Serialize(encodedSchema{
			Kind: kind(reflect.Struct), Name: []byte(name), Fields: [][]byte{field, field}})})
	}
	_, err := DecodeRegistry(encoder.Serialize(doubled))
	require.Error(t, err, "every level doubles the size")
	_, err = DecodeRegistry(encoder.Serialize(registryEntities{{"A", structOf("A", named(reflect.Uint8, ""))}}))
	require.NoError(t, err)
}

// TestRefsLengthOverElements: the length is a number the peer chose.
func TestRefsLengthOverElements(t *testing.T) {
	pack := getTestPack()
	leaf, err := pack.Add(encoder.Serialize(encodedRefsNode{Length: 1 << 31, Elements: []cipher.SHA256{{1}}}))
	require.NoError(t, err)
	for name, er := range map[string]encodedRefs{
		"no branches":    {Depth: 1, Degree: 16, Length: 1},
		"no leafs":       {Depth: 0, Degree: 16, Length: 1 << 31},
		"branch too big": {Depth: 1, Degree: 16, Length: 1 << 31, Elements: []cipher.SHA256{leaf}},
	} {
		hash, err := pack.Add(encoder.Serialize(er))
		require.NoError(t, err)
		_, err = (&Refs{Hash: hash}).HashByIndex(pack, int(er.Length)-1)
		require.ErrorIs(t, err, ErrInvalidRefs, name)
	}
}

// TestSchemaSizeOfClaimedLength covers lengths far over the data.
func TestSchemaSizeOfClaimedLength(t *testing.T) {
	u64 := &schema{kind: reflect.Uint64}
	_, err := schemaArraySliceSize(u64, 1<<31-1, 4, make([]byte, 12))
	require.ErrorIs(t, err, ErrInvalidSchemaOrData)
	n, err := schemaArraySliceSize(u64, 1, 4, make([]byte, 12))
	require.NoError(t, err)
	require.Equal(t, 12, n)
	n, err = schemaArraySliceSize(&structSchema{schema: schema{kind: reflect.Struct}}, 1<<31-1, 4, make([]byte, 4))
	require.NoError(t, err)
	require.Equal(t, 4, n)
}
