package ast

// reflectTableComposite names an array, slice or pointer type by its kind,
// element and length.
type reflectTableComposite struct {
	reflectTableCompositeKind         int32
	reflectTableCompositeElement      int32
	reflectTableCompositeElementCount int32
}
