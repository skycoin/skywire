package llvm

import (
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// Stats counts the instructions of a module by how they were emitted.
// StatsInline and StatsFallback count scalar opcodes, by opcode, StatsRuntime
// the other instructions that call the runtime. StatsAlloca and StatsShadow
// count the frame regions kept in registers and in cx_mem.
type Stats struct {
	StatsInline   map[ir.Opcode]int
	StatsFallback map[ir.Opcode]int
	StatsRuntime  int
	StatsAlloca   int
	StatsShadow   int
}
