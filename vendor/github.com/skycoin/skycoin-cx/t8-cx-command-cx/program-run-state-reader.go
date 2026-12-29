package cx

import (
	"sync/atomic"

	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	hostabilive "github.com/skycoin/skycoin-cx/t2-cx-host-hostabilive"
)

// ProgramRunStateReader reads what one run of ProgramRun does, from any
// goroutine and at any time. Its zero value is ready for one run.
type ProgramRunStateReader struct {
	// ProgramRunStateReaderCounted also counts how often the run entered each state
	// and for how long. It reads the clock at every change. Set it before the run.
	ProgramRunStateReaderCounted bool

	programRunStateReaderState atomic.Pointer[runstate.CxRunState]
}

// ProgramRunStateReaderCodeRead returns what the run does now, see docs/RunState.md.
// It is CxRunStateCodeNotStarted until the program is compiled.
func (reader *ProgramRunStateReader) ProgramRunStateReaderCodeRead() runstate.CxRunStateCode {
	state := reader.programRunStateReaderState.Load()
	if state == nil {
		return runstate.CxRunStateCodeNotStarted
	}
	return state.CxRunStateCodeRead()
}

// ProgramRunStateReaderCountRead returns how often the run entered code and how many
// nanoseconds it stayed there, 0 when ProgramRunStateReaderCounted is false.
func (reader *ProgramRunStateReader) ProgramRunStateReaderCountRead(code runstate.CxRunStateCode) (entryCount uint64, nanoseconds int64) {
	state := reader.programRunStateReaderState.Load()
	if state == nil || state.CxRunStateProfileOf() == nil {
		return 0, 0
	}
	return state.CxRunStateProfileOf().CxRunStateProfileRead(code)
}

// programRunStateReaderStart gives the reader the state of its run.
func (reader *ProgramRunStateReader) programRunStateReaderStart(state *runstate.CxRunState) {
	if reader.ProgramRunStateReaderCounted {
		state.CxRunStateProfileStart(hostabilive.ClockMonotonicMake())
	}
	state.CxRunStateShortCommandsShow()
	reader.programRunStateReaderState.Store(state)
}
