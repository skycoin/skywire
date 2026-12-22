package gostd

// objectReferenceSlot is one object of the table and the generation of
// its slot, which a release raises.
type objectReferenceSlot struct {
	SlotObject     any
	SlotGeneration int32
}
