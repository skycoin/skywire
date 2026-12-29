//go:build cxfx

// VIOLATION HOST-130: T, reads the clock of the host for an event. It needs the new command
// cx-host-abi.window_event-read.

package graphics

import (
	"time"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

type Event struct {
	eventType EventType
	action    ActionType
	time      uint64
	// horizontal and vertical are the width and height of a size event and
	// the x and y of a position, cursor or mouse event.
	horizontal float64
	vertical   float64
	key        int32
	scancode   int64
	mods       int32
}

// EventPush queues event for the callbacks of the run of prgrm, with the time
// it came.
func EventPush(prgrm *ast.CXProgram, event Event) {
	event.time = uint64(time.Now().UnixNano())
	state := runStateOf(prgrm)
	state.CxfxEventsLock.Lock()
	defer state.CxfxEventsLock.Unlock()
	state.CxfxEvents = append(state.CxfxEvents, event)
}
