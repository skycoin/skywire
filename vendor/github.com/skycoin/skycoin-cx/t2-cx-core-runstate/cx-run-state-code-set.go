package runstate

// CxRunStateCodeRead returns what the run does now. Any goroutine may call it. The
// first call also asks the run to set the code for short commands, see
// CxRunStateShortCommandsShow.
func (state *CxRunState) CxRunStateCodeRead() CxRunStateCode {
	state.CxRunStateShortCommandsShow()
	return CxRunStateCode(state.cxRunStateCode.Load())
}

// CxRunStateCodeSet sets what the run does now and returns what it did before.
// Only the goroutine of the run, or its caller while the run stands, calls it.
func (state *CxRunState) CxRunStateCodeSet(code CxRunStateCode) CxRunStateCode {
	previous := CxRunStateCode(state.cxRunStateCode.Load())
	if previous != code {
		state.cxRunStateCode.Store(uint32(code))
		if state.cxRunStateProfile != nil {
			state.cxRunStateProfile.cxRunStateProfileChange(previous, code)
		}
	}
	return previous
}

// CxRunStateShortCommandsShow makes the run set its code for commands that reach only
// memory, the clock or random numbers too. They take less time than two
// atomic stores should add, so a run without a reader leaves them out.
func (state *CxRunState) CxRunStateShortCommandsShow() {
	if !state.cxRunStateShortCommandsShown.Load() {
		state.cxRunStateShortCommandsShown.Store(true)
	}
}

// CxRunStateShortCommandsShown reports whether a reader asked for the short commands.
func (state *CxRunState) CxRunStateShortCommandsShown() bool {
	return state.cxRunStateShortCommandsShown.Load()
}
