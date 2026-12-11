package valuetypes

type Code int

const (
	UNUSED Code = iota //reserve zero value, if this value appears, program should crash; should be assert

	BOOL

	I8
	I16
	I32
	I64

	UI8
	UI16
	UI32
	UI64

	F32
	F64

	POINTER
	STR

	ARRAY
	SLICE
	STRUCT

	FUNC
	AFF

	UNDEFINED
	IDENTIFIER
	// INVALID types a placeholder for a value whose compile error is recorded.
	INVALID

	COUNT
)

// TypeName returns the CX source name of t.
func (t Code) TypeName() CXTypeName {
	return definitions[t].typeName
}

// TypeNameBytes returns the bytes of TypeName without building a string, for
// printing on the run path (#412). The caller must not write to them.
func (t Code) TypeNameBytes() []byte {
	return definitionNames[t]
}

func (t Code) Size() Pointer {
	//	panicIf(!definitions[t].size.Valid(), CXRuntimeInvalidArgument)
	return definitions[t].sizeBytes
}

func (t Code) Primitive() bool {
	return definitions[t].primitive
}
