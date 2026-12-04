//go:build !nocxos

package fileopcodes

import opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"

// The run errors osproc.Run and the osproc.Run* opcodes return, the values of
// the osproc.RUN_* constants.
const (
	OsprocRunSuccess = iota
	OsprocRunEmptyCommand
	OsprocRunPanic
	OsprocRunStartFailed
	OsprocRunWaitFailed
	OsprocRunTimeout
	OsprocRunGidInvalid
	OsprocRunUnsupported
	OsprocRunTableFull
)

// constantCodeOsprocRunFirst is the constant code of osproc.RUN_SUCCESS, and
// each run error after it takes the next code.
const constantCodeOsprocRunFirst = 0x3FFFF

// OsprocConstantsInit registers the osproc.RUN_* constants through constantAdd,
// actions.ConstI32Add in cx, which keeps the compiler out of the cx build
// core.
func OsprocConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
	runErrorNames := [...]opcodetable.CXBuiltinName{"SUCCESS", "EMPTY_CMD", "PANIC", "START_FAILED", "WAIT_FAILED", "TIMEOUT", "HANDLE_INVALID", "UNSUPPORTED", "HANDLE_TABLE_FULL"}
	for runError, runErrorName := range runErrorNames {
		constantAdd(constantCodeOsprocRunFirst+runError, "osproc.RUN_"+runErrorName, int32(runError))
	}
}
