package reflecttable

// Type is a type record as the compiler builds it.
type Type struct {
	TypeKind         int32
	TypeSizeBytes    int32
	TypeAlignment    int32
	TypeName         int32
	TypeElement      int32
	TypeElementCount int32
	TypeFields       []Field
	TypeMethods      []Method
	TypeFunction     int32
}
