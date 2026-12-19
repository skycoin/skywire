package ast

// AffordanceMemory is the segment mem(...) selects.
type AffordanceMemory int32

const (
	AffordanceMemoryData AffordanceMemory = iota
	AffordanceMemoryStack
	AffordanceMemoryHeap
	AffordanceMemoryCount
)
