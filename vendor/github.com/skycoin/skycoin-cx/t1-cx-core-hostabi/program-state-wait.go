package hostabi

// ProgramStateWaitNanosecondsRead returns the rest of the wait that the last
// command started, 0 without one.
func (state *ProgramState) ProgramStateWaitNanosecondsRead() int64 {
	if state.programStateWaitHost == nil {
		return 0
	}
	return state.programStateWaitHost.CommandHostWaitNanosecondsRead()
}

// ProgramStateWaitRun returns when the wait of the last command is over.
func (state *ProgramState) ProgramStateWaitRun() {
	if state.programStateWaitHost != nil {
		state.programStateWaitHost.CommandHostWaitRun()
	}
}

// ProgramStateWaitEnd ends the wait of the run, for a stop of it. Any goroutine
// may call it.
func (state *ProgramState) ProgramStateWaitEnd() {
	if state.programStateWaitHost != nil {
		state.programStateWaitHost.CommandHostWaitEnd()
	}
}
