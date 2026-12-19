package ir

// PrintPlanKind is the kind of a node of a print plan, how OpcodePrintPlan
// and OpcodeFormatPlan print a whole value with printf %v, as
// PrintableValueAppend does. A plan lies in ImageText: a byte that is 1 when
// operand A holds the address of the value rather than being it, a uint32
// added to that address, then one node. Every node is its kind byte, the
// uint32 offset after the header where the node ends, then its fields, all
// little endian. See docs/IR.md "Strings and print plans".
type PrintPlanKind uint8

const (
	// PrintPlanKindAtomic prints the value of the types.Code byte that follows.
	PrintPlanKindAtomic PrintPlanKind = iota + 1
	// PrintPlanKindPointer prints the pointer at the address, or <nil>.
	PrintPlanKindPointer
	// PrintPlanKindAddress prints the address itself, &v of a value.
	PrintPlanKindAddress
	// PrintPlanKindAmpersand prints & and then its child node.
	PrintPlanKindAmpersand
	// PrintPlanKindArray prints uint32 count elements of the child node,
	// uint32 stride bytes apart, then a separator byte, 1 for a space.
	PrintPlanKindArray
	// PrintPlanKindSlice is PrintPlanKindArray for the slice whose pointer
	// is at the address, its stride and separator byte before the child.
	PrintPlanKindSlice
	// PrintPlanKindStruct prints uint32 count fields as {name: value, ...},
	// each a uint32 name length, the name, a uint32 offset and its node.
	PrintPlanKindStruct
	// PrintPlanKindStructPointer prints the struct of uint32 size bytes the
	// pointer at the address points to as &{...}, or <nil>.
	PrintPlanKindStructPointer
	// PrintPlanKindReference prints the node at the uint32 offset that
	// follows, a struct a field points back to.
	PrintPlanKindReference
)
