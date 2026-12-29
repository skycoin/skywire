//go:build !cxcore || cxcorelibrarynet

// VIOLATION HOST-085: H, the program holds the sockets of the host. It moves to cx-host.

package ast

import (
	networkbatch "github.com/skycoin/skycoin-cx/t1-cx-core-networkbatch"
)

// ProgramNetState is the net runtime of one program run.
type ProgramNetState = networkbatch.NetState

// programNetStop ends the wait of a net.Update of prgrm.
func programNetStop(prgrm *CXProgram) {
	if prgrm.ProgramNet != nil {
		prgrm.ProgramNet.NetStopRequest()
	}
}
