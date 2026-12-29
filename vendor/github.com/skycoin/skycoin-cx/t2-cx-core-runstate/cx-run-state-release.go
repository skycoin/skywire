package runstate

import "github.com/skycoin/skycoin-cx/t1-cx-core-cipherstate"

// CxRunStateRelease releases what the managers of a run hold. A run that a
// failed check ended calls it, see docs/RunState.md.
func (state *CxRunState) CxRunStateRelease() {
	libraryStatesRelease(state.CxRunStateLibraries[:])
	libraryStatesRelease(state.CxRunStatePackages[:])
	state.HashStateMng = cipherstate.HashStateMng{}
}

func libraryStatesRelease(states []LibraryState) {
	for index, state := range states {
		if state != nil {
			state.LibraryStateRelease()
			states[index] = nil
		}
	}
}
