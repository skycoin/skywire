package ast

// ExtensionVmFunction is the vm form of a registered function that takes and
// returns only scalars. It reads its inputs and then writes its outputs in
// memory from block, packed in order, as the vm forms of the libraries do.
type ExtensionVmFunction func(memory []byte, block uint32)
