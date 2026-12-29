package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
)

// RuntimeErrorRunStateCode returns which end of a run the runtime error of
// prgrm is.
func (prgrm *CXProgram) RuntimeErrorRunStateCode() runstate.CxRunStateCode {
	if _, difference := prgrm.RuntimeError.RuntimeErrorRecordPanicValue.(RuntimeReplayDifference); difference {
		return runstate.CxRunStateCodeEndedReplayDifference
	}
	switch prgrm.RuntimeError.RuntimeErrorRecordCode {
	case valuetypes.CXAssert:
		return runstate.CxRunStateCodeEndedAssert
	case valuetypes.CXRuntimeStepLimit:
		return runstate.CxRunStateCodeEndedLimit
	case valuetypes.CXRuntimeNotImplemented, valuetypes.CXRuntimeLibraryDisabled:
		return runstate.CxRunStateCodeEndedOpcodeRefused
	}
	return runstate.CxRunStateCodeEndedFault
}
