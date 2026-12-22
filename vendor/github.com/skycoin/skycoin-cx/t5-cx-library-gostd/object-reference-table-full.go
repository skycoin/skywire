package gostd

// ObjectReferenceTableFull is the runtime error of a new object reference
// when the table holds the most it can, about a million.
type ObjectReferenceTableFull struct{}

func (ObjectReferenceTableFull) Error() string {
	return "Go object reference table is full, release the references no longer used"
}
