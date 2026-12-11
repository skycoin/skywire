package llvm

// An array whose address never leaves its function is an alloca, and each
// global is its own LLVM global, so neither shares cx_mem with the rest of
// the program (optimizations/0005). An address slot that points into such
// a region holds the offset into the region instead of the vm address.

// addressRegion is a frame region of the current function, or a global
// region when addressRegionGlobal is set.
type addressRegion struct {
	addressRegionGlobal bool
	addressRegionIndex  int
}
