package runstate

import "sync/atomic"

// CxRunStateProfile counts how often a run entered each CxRunStateCode and how long it
// stayed there. Only the run writes it and any goroutine reads it. The time
// comes from the clock of the host, so it never reaches the program or a record.
type CxRunStateProfile struct {
	cxRunStateProfileClock            func() int64
	cxRunStateProfileEntryNanoseconds int64
	cxRunStateProfileEntryCounts      [CxRunStateCodeCount]atomic.Uint64
	cxRunStateProfileNanoseconds      [CxRunStateCodeCount]atomic.Int64
}

// CxRunStateProfileStart counts the states of the run from now on.
// clockNanoseconds is the monotonic clock of the host. The caller starts it
// before the run.
func (state *CxRunState) CxRunStateProfileStart(clockNanoseconds func() int64) {
	profile := &CxRunStateProfile{cxRunStateProfileClock: clockNanoseconds, cxRunStateProfileEntryNanoseconds: clockNanoseconds()}
	profile.cxRunStateProfileEntryCounts[state.cxRunStateCode.Load()].Store(1)
	state.CxRunStateShortCommandsShow()
	state.cxRunStateProfile = profile
}

// CxRunStateProfileOf returns the counts of the run, nil when nobody asked for them.
func (state *CxRunState) CxRunStateProfileOf() *CxRunStateProfile {
	return state.cxRunStateProfile
}

// cxRunStateProfileChange ends the time of previous and starts that of code.
func (profile *CxRunStateProfile) cxRunStateProfileChange(previous CxRunStateCode, code CxRunStateCode) {
	now := profile.cxRunStateProfileClock()
	profile.cxRunStateProfileNanoseconds[previous].Add(now - profile.cxRunStateProfileEntryNanoseconds)
	profile.cxRunStateProfileEntryNanoseconds = now
	profile.cxRunStateProfileEntryCounts[code].Add(1)
}

// CxRunStateProfileRead returns how often the run entered code and how many
// nanoseconds it stayed there, without the stay that still lasts.
func (profile *CxRunStateProfile) CxRunStateProfileRead(code CxRunStateCode) (entryCount uint64, nanoseconds int64) {
	return profile.cxRunStateProfileEntryCounts[code].Load(), profile.cxRunStateProfileNanoseconds[code].Load()
}
