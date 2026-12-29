package hostabirecord

// The wait of a recorded run is the wait of its inner host. A ReplayHost has
// none, so a replay goes on at once.

// CommandHostWaitNanosecondsRead returns the rest of the wait.
func (host *RecordHost) CommandHostWaitNanosecondsRead() int64 {
	if host.recordHostInnerWait == nil {
		return 0
	}
	return host.recordHostInnerWait.CommandHostWaitNanosecondsRead()
}

// CommandHostWaitRun returns when the wait is over.
func (host *RecordHost) CommandHostWaitRun() {
	if host.recordHostInnerWait != nil {
		host.recordHostInnerWait.CommandHostWaitRun()
	}
}

// CommandHostWaitEnd ends this wait and every later one.
func (host *RecordHost) CommandHostWaitEnd() {
	if host.recordHostInnerWait != nil {
		host.recordHostInnerWait.CommandHostWaitEnd()
	}
}
