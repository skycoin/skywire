package hostabi

// CommandWaitHost is a CommandHost whose clock-monotonic_nanoseconds-wait only
// starts the wait, so the run can return to its caller. A replay has none.
type CommandWaitHost interface {
	// CommandHostWaitNanosecondsRead returns the rest of the wait, 0 when it is
	// over or was ended.
	CommandHostWaitNanosecondsRead() int64
	// CommandHostWaitRun returns when the wait is over or was ended.
	CommandHostWaitRun()
	// CommandHostWaitEnd ends this wait and every later one. Any goroutine may
	// call it.
	CommandHostWaitEnd()
}
