package lower

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering reads the operators and
	// allocates nothing at run time, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// timeSleep lowers time.Sleep to the wait command with the type of its i32
// milliseconds in InstrM. False leaves the call to the old loop.
func (s *state) timeSleep(code []ir.Instr, inputs []ast.CXTypeSignatureIndex) ([]ir.Instr, bool) {
	if len(inputs) != 1 {
		return code, false
	}
	lowered, milliseconds, reason := s.read(code, inputs[0])
	if reason != ReasonNone {
		return code, false
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeHostAbiClockMonotonicNanosecondsWait, InstrM: uint32(valuetypes.I32)}
	operandSet(s.stateProgram, &in, 0, milliseconds)
	return append(lowered, in), true
}
