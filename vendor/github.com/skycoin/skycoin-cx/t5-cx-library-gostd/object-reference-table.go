package gostd

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// A Go object that crosses into CX, such as a *strings.Builder or a
// time.Time, stays in Go in objectReferences and CX holds an i32 reference
// to it, see docs/GoStandardLibrary.md. A reference is the slot plus one in
// its low 20 bits and the generation of the slot above them, so a released
// reference never names the object that takes its slot next.
const (
	objectReferenceSlotBits      = 20
	objectReferenceSlotCountMax  = 1<<objectReferenceSlotBits - 1
	objectReferenceGenerationMax = 1<<(31-objectReferenceSlotBits) - 1
)

// objectReferenceTable holds the Go objects a program has references to.
// A released slot is reused by the next object.
type objectReferenceTable struct {
	TableSlots     []objectReferenceSlot
	TableFreeSlots []int32
}

// VIOLATION: state outside a value passed in. Owner: t5-cx-library-gostd;
// the functions of t4-cx-runtime-extension take only the program, as the
// value references of t5-cx-library-javascript do.
var objectReferences objectReferenceTable

// objectReferenceTableReset drops every object, at the end of each run.
func objectReferenceTableReset() {
	objectReferences = objectReferenceTable{}
}

// objectReferenceAdd keeps referencedObject and returns its reference, 0
// when referencedNil. A full table raises ObjectReferenceTableFull and
// returns 0.
func objectReferenceAdd(prgrm *ast.CXProgram, referencedObject any, referencedNil bool) int32 {
	if referencedNil {
		return 0
	}
	table := &objectReferences
	var slot int32
	if count := len(table.TableFreeSlots); count > 0 {
		slot = table.TableFreeSlots[count-1]
		table.TableFreeSlots = table.TableFreeSlots[:count-1]
	} else {
		if len(table.TableSlots) >= objectReferenceSlotCountMax {
			ast.RuntimeFaultRaise(prgrm, ObjectReferenceTableFull{})
			return 0
		}
		table.TableSlots = append(table.TableSlots, objectReferenceSlot{})
		slot = int32(len(table.TableSlots) - 1)
	}
	table.TableSlots[slot].SlotObject = referencedObject
	return table.TableSlots[slot].SlotGeneration<<objectReferenceSlotBits | (slot + 1)
}

// objectReferenceSlotOf returns the slot reference names, or -1 when it
// names no live object: 0, a negative number, a slot never given, or a
// released one.
func objectReferenceSlotOf(reference int32) int32 {
	slot := reference&objectReferenceSlotCountMax - 1
	if reference <= 0 || int(slot) >= len(objectReferences.TableSlots) {
		return -1
	}
	if objectReferences.TableSlots[slot].SlotObject == nil || objectReferences.TableSlots[slot].SlotGeneration != reference>>objectReferenceSlotBits {
		return -1
	}
	return slot
}

// objectReferenceObject returns the object reference names, nil for a
// reference that names none. The handler then checks its type and calls
// objectReferenceFault.
func objectReferenceObject(reference int32) any {
	slot := objectReferenceSlotOf(reference)
	if slot < 0 {
		return nil
	}
	return objectReferences.TableSlots[slot].SlotObject
}

// objectReferenceFault raises the runtime error of a reference a handler
// cannot use as the type of expected, a nil pointer of it. It is
// ObjectReferenceInvalid when reference names no object and
// ObjectReferenceTypeMismatch when it names one of another type.
func objectReferenceFault(prgrm *ast.CXProgram, reference int32, expected any) {
	if objectReferenceSlotOf(reference) < 0 {
		ast.RuntimeFaultRaise(prgrm, ObjectReferenceInvalid{InvalidReference: reference})
		return
	}
	ast.RuntimeFaultRaise(prgrm, ObjectReferenceTypeMismatch{MismatchReference: reference, MismatchExpected: expected})
}

// objectReferenceRelease forgets the object reference names, so Go can
// collect it and its slot is reused. A reference that names no object
// raises ObjectReferenceInvalid.
func objectReferenceRelease(prgrm *ast.CXProgram, reference int32) {
	slot := objectReferenceSlotOf(reference)
	if slot < 0 {
		ast.RuntimeFaultRaise(prgrm, ObjectReferenceInvalid{InvalidReference: reference})
		return
	}
	table := &objectReferences
	table.TableSlots[slot].SlotObject = nil
	table.TableSlots[slot].SlotGeneration = (table.TableSlots[slot].SlotGeneration + 1) & objectReferenceGenerationMax
	table.TableFreeSlots = append(table.TableFreeSlots, slot)
}

// objectReferenceCount returns how many objects the table holds, which a
// program reads to find the references it never released.
func objectReferenceCount() int32 {
	return int32(len(objectReferences.TableSlots) - len(objectReferences.TableFreeSlots))
}
