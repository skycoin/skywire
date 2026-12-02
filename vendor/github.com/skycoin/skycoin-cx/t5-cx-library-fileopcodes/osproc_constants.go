//go:build !nocxos

package fileopcodes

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
func OsprocConstantsInit(constantAdd func(code int, name string, value int32)) {
	names := [...]string{"SUCCESS", "EMPTY_CMD", "PANIC", "START_FAILED", "WAIT_FAILED", "TIMEOUT", "HANDLE_INVALID", "UNSUPPORTED", "HANDLE_TABLE_FULL"}
	for value, name := range names {
		constantAdd(constantCodeOsprocRunFirst+value, "osproc.RUN_"+name, int32(value))
	}
}
