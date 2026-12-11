package vm

// ExtensionCallRunner runs the vm form of the registered function index on
// the block at block of memory and reports false when it has none.
type ExtensionCallRunner func(index uint32, memory []byte, block uint32) bool
