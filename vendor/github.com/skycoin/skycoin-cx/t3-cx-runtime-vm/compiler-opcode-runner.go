package vm

import (
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// CompilerOpcodeRunner runs the sys/compiler opcode op on the block at
// offset of memory, decision D152. table is the address of the type table
// of reflect and store holds the images. vm does not link the Go compiler,
// so cx gives the machine a runner that does.
type CompilerOpcodeRunner func(op ir.Opcode, memory []byte, offset uint32, table uint32, store *ir.ImageStore)
