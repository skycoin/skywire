package lower

import (
	"fmt"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Only the run state is
	// read here, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// operand is one lowered operand, a byte offset the instruction reads or
// writes directly.
type operand struct {
	operandOffset    uint32
	operandFrame     bool
	operandSizeBytes uint32
}

// operandSet puts lowered in operand slot i of in, 0 to 3 for A to D.
func operandSet(prgrm *ast.CXProgram, in *ir.Instr, i int, lowered operand) {
	var mode ir.InstrMode
	switch i {
	case 0:
		in.InstrA = lowered.operandOffset
		mode = ir.InstrModeFrameA
	case 1:
		in.InstrB = lowered.operandOffset
		mode = ir.InstrModeFrameB
	case 2:
		in.InstrC = lowered.operandOffset
		mode = ir.InstrModeFrameC
	case 3:
		in.InstrD = lowered.operandOffset
		mode = ir.InstrModeFrameD
	default:
		assert.RunInvariantTrue(&prgrm.CxIrState.CxIrStateRunInvariant, false, assert.ViolationText(fmt.Sprintf("lower: operand slot %d", i)))
	}
	if lowered.operandFrame {
		in.InstrMode |= mode
	}
}
