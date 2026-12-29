package gc

// Kind is what a Type value is.
type Kind uint8

const (
	// KindPointer is a pointer, followed to the value it points to.
	KindPointer Kind = iota + 1
	// KindSlice is a slice, followed to each element.
	KindSlice
	// KindStr is a str, whose object holds no references.
	KindStr
	// KindArray is an array, walked element by element in place.
	KindArray
	// KindStruct is a struct, walked field by field in place.
	KindStruct
)
