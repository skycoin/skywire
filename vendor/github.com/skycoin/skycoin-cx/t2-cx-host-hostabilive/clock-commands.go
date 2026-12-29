package hostabilive

import (
	"time"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// clockMonotonicStart is the 0 of the monotonic clock of a new host.
func clockMonotonicStart() time.Time {
	return time.Now()
}

// clockMonotonicNanosecondsRead gives the time since the host started. It never
// goes back when somebody sets the clock of the computer.
func (host *LiveHost) clockMonotonicNanosecondsRead(command hostabi.Command) {
	command.CommandFieldSet(hostabi.ClockMonotonicNanosecondsReadNanosecondsOffset, time.Since(host.liveHostClockStart).Nanoseconds())
}

// clockWallNanosecondsRead gives the time since 1970 UTC, as time.UnixNano.
func clockWallNanosecondsRead(command hostabi.Command) {
	command.CommandFieldSet(hostabi.ClockWallNanosecondsReadNanosecondsOffset, time.Now().UnixNano())
}
