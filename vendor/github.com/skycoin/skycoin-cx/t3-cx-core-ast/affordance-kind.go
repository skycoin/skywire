package ast

// AffordanceKind is what an aff value selects, the first i32 of the value.
// The zero value selects the whole program, as #{} does. See "Affordances"
// in docs/IR.md.
type AffordanceKind int32

const (
	AffordanceKindProgram AffordanceKind = iota
	// AffordanceKindMemory is mem(data), mem(stack) or mem(heap),
	// AffordanceValueTarget holds the AffordanceMemory.
	AffordanceKindMemory
	AffordanceKindPackage
	AffordanceKindFunction
	AffordanceKindStruct
	// AffordanceKindGlobal and AffordanceKindLocal are var(name), a global
	// or a variable of AffordanceValueTarget, the function.
	AffordanceKindGlobal
	AffordanceKindLocal
	AffordanceKindCount
)
