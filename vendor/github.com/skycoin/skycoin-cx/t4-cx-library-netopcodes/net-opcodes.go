package netopcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-networkbatch"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// netBufferView returns the bytes of the ui8 array or the elements of the
// []ui8 slice value, in place in program memory, or false after it raised the
// runtime error of any other buffer.
func netBufferView(prgrm *ast.CXProgram, cxValue *ast.CXValue) ([]byte, bool) {
	signature := cxValue.TypeSignature
	if signature.TypeGet(prgrm) == valuetypes.UI8 {
		switch signature.Type {
		case ast.TypeArrayAtomic:
			return prgrm.Memory[cxValue.Offset : cxValue.Offset+signature.ArraySizeGet(prgrm)], true
		case ast.TypeSliceAtomic:
			return cxValue.SliceBytesGet(prgrm), true
		}
	}
	ast.RuntimeFaultRaise(prgrm, netBufferTypeInvalid{})
	return nil, false
}

// netBufferLength clamps bufferUsedBytes, the length the program passes, to
// the buffer.
func netBufferLength(buffer []byte, bufferUsedBytes int32) []byte {
	return buffer[:max(0, min(int(bufferUsedBytes), len(buffer)))]
}

// OpNetUpdate is net.Update. A replay that runs out of updates ends the
// program with a runtime error, since the program then differs from the
// recorded one.
func OpNetUpdate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	waitMilliseconds := inputs[0].I32Get(prgrm)
	if waitMilliseconds != 0 {
		defer prgrm.CxRunState.CxRunStateCodeSet(prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostAnswerWait))
	}
	count := prgrm.ProgramNet.NetUpdate(waitMilliseconds)
	if count < 0 {
		ast.RuntimeFaultRaise(prgrm, networkbatch.NetReplayRecordMismatch{})
		return
	}
	outputs[0].I32Set(prgrm, count)
}

func OpNetReadyCount(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetReadyCount())
}

func OpNetReadyNext(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	socketIndex, trigger, entryIndex, detail := prgrm.ProgramNet.NetReadyNext()
	outputs[0].I32Set(prgrm, socketIndex)
	outputs[1].I32Set(prgrm, int32(trigger))
	outputs[2].I32Set(prgrm, entryIndex)
	outputs[3].I32Set(prgrm, detail)
}

func OpNetClock(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, prgrm.ProgramNet.NetClock())
}

func OpNetRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetRead(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer, inputs[3].I32Get(prgrm)))
}

func OpNetWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[1])
	if !valid {
		return
	}
	buffer = netBufferLength(buffer, inputs[2].I32Get(prgrm))
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetWrite(inputs[0].I32Get(prgrm), buffer))
}

func OpNetClose(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, prgrm.ProgramNet.NetClose(inputs[0].I32Get(prgrm)))
}

func OpNetTimeoutSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, prgrm.ProgramNet.NetTimeoutSet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpNetTCPListen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetTCPListen(netAddress(prgrm, inputs)))
}

func OpNetTCPDial(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetTCPDial(netAddress(prgrm, inputs)))
}

func OpNetUDPListen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetUDPListen(netAddress(prgrm, inputs)))
}

func OpNetUDPDial(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetUDPDial(netAddress(prgrm, inputs)))
}

func OpNetUDPReadFrom(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	readSizeBytes, peer := prgrm.ProgramNet.NetUDPReadFrom(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer, inputs[3].I32Get(prgrm))
	outputs[0].I32Set(prgrm, readSizeBytes)
	outputs[1].I32Set(prgrm, peer)
}

func OpNetUDPWriteTo(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	buffer = netBufferLength(buffer, inputs[3].I32Get(prgrm))
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetUDPWriteTo(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer))
}

func OpNetUDPPeerResolve(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramNet.NetUDPPeerResolve(netAddress(prgrm, inputs)))
}

// netAddress joins the host and port of inputs as Go's net package takes
// them.
func netAddress(prgrm *ast.CXProgram, inputs []ast.CXValue) []byte {
	return networkbatch.NetAddressAppend(nil, inputs[0].StrBytesGet(prgrm), inputs[1].I32Get(prgrm))
}

func OpNetWriteWaitSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, prgrm.ProgramNet.NetWriteWaitSet(inputs[0].I32Get(prgrm), inputs[1].BoolGet(prgrm)))
}

func OpNetReadPauseSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, prgrm.ProgramNet.NetReadPauseSet(inputs[0].I32Get(prgrm), inputs[1].BoolGet(prgrm)))
}
