package ast

type CXTypeSignature_Struct struct {
	// Fields stores what fields are being accessed from the
	// `CXArgument` and in what order. Whenever a `DerefField` in
	// `DereferenceOperations` is found, we consume a field from
	// `Field` to determine the new offset to the desired
	// value.
	// VIOLATION VMSIZE-016: a slice read for every struct operand, #418.
	Fields []CXArgumentIndex

	// OBJMODEL: CXStructGid, phase 5 #337.
	// Now a pointer at rest, site S0272.
	// VIOLATION VMSIZE-017: a pointer read for struct sizes, #418.
	StructType *CXStruct
}
