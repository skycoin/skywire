package lower

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// opcodeEntry maps a language opcode to the image opcode with the same
// operands, inputs then outputs as A, B and C.
type opcodeEntry struct {
	opcodeEntryName    opcodetable.CXBuiltinName
	opcodeEntryOpcode  ir.Opcode
	opcodeEntryInputs  int
	opcodeEntryOutputs int
}
