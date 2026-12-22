//go:build !cxcore || cxcorelibrarynet

package ast

import (
	networkbatch "github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
)

// ProgramNetState is the net runtime of one program run.
type ProgramNetState = networkbatch.NetState

// programNetStop ends the wait of a net.Update of prgrm.
func programNetStop(prgrm *CXProgram) {
	if prgrm.ProgramNet != nil {
		prgrm.ProgramNet.NetStopRequest()
	}
}
