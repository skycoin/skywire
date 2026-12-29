package hostabilive

import (
	"math"
	"time"

	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// clockMonotonicNanosecondsWait starts a wait on the monotonic clock. The run
// ends it with CommandHostWaitRun, or its caller waits for it.
func (host *LiveHost) clockMonotonicNanosecondsWait(command hostabi.Command) {
	waitNanoseconds := command.CommandField(hostabi.ClockMonotonicNanosecondsWaitWaitNanosecondsOffset)
	host.liveHostWaitEndNanoseconds = 0
	if waitNanoseconds < 0 {
		command.CommandErrorSet(hostabi.CommandErrorRange)
		return
	}
	if waitNanoseconds > 0 {
		now := time.Since(host.liveHostClockStart).Nanoseconds()
		host.liveHostWaitEndNanoseconds = now + min(waitNanoseconds, math.MaxInt64-now)
	}
}

// CommandHostWaitNanosecondsRead returns the rest of the wait.
func (host *LiveHost) CommandHostWaitNanosecondsRead() int64 {
	if host.liveHostWaitEndNanoseconds == 0 {
		return 0
	}
	select {
	case <-host.liveHostWaitStopped:
		return 0
	default:
	}
	return max(0, host.liveHostWaitEndNanoseconds-time.Since(host.liveHostClockStart).Nanoseconds())
}

// CommandHostWaitRun sleeps for the rest of the wait or until CommandHostWaitEnd.
func (host *LiveHost) CommandHostWaitRun() {
	if nanoseconds := host.CommandHostWaitNanosecondsRead(); nanoseconds > 0 {
		timer := time.NewTimer(time.Duration(nanoseconds))
		select {
		case <-timer.C:
		case <-host.liveHostWaitStopped:
			timer.Stop()
		}
	}
	host.liveHostWaitEndNanoseconds = 0
}

// CommandHostWaitEnd ends this wait and every later one.
func (host *LiveHost) CommandHostWaitEnd() {
	host.liveHostWaitStop()
}
