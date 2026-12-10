//go:build !nocxos

package osopcodes

import (
	"time"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

func makeTimestamp() int64 {
	return time.Now().UnixNano() / (int64(time.Millisecond) / int64(time.Nanosecond))
}

// OpTimeUnixMilli reads the host clock for the clock library, discouraged as it
// breaks self-containment. Pass the time in as an argument instead.
func OpTimeUnixMilli(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, makeTimestamp())
}

// OpTimeUnixNano reads the host clock for the clock library, discouraged as it
// breaks self-containment. Pass the time in as an argument instead.
func OpTimeUnixNano(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, time.Now().UnixNano())
}

// OpTimeSleep waits on the host clock for the clock library, discouraged as it
// breaks self-containment. Count steps or net.Update batches instead.
func OpTimeSleep(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	time.Sleep(time.Duration(inputs[0].I32Get(prgrm)) * time.Millisecond)
}
