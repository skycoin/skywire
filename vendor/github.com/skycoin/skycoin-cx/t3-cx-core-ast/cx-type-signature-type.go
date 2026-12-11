package ast

// CXTypeSignatureType enum contains CXTypeSignature types.
type CXTypeSignatureType int

const (
	TypeUnused CXTypeSignatureType = iota
	TypeAtomic
	TypePointerAtomic
	TypeArrayAtomic
	TypePointerArrayAtomic
	TypeSliceAtomic
	TypePointerSliceAtomic

	TypeStruct
	TypePointerStruct
	TypeArrayStruct
	TypePointerArrayStruct
	TypeSliceStruct
	TypeSlicePointerStruct

	TypeComplex
	TypePointerComplex
	TypeArrayComplex
	TypeArrayPointerComplex
	TypeSliceComplex
	TypeSlicePointerComplex

	// For CXArgument usage
	// To be deprecated
	TypeCXArgumentDeprecate
)
