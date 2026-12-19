package llvm

// region is a byte range of a frame or of the scratch that becomes one
// alloca, or stays in cx_mem when regionShadow is set.
type region struct {
	regionStart  uint32
	regionEnd    uint32
	regionShadow bool
	regionName   llvmValueText
}
