package llvm

// access is one operand of an instruction, accessWhich 0 to 3 for A to D.
// An address access takes the address of a variable, which must stay in
// memory.
type access struct {
	accessWhich     int
	accessSizeBytes uint32
	accessAddress   bool
}
