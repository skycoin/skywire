package netopcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// netBufferTypeInvalid is the runtime error of a buffer that is not a ui8
// array.
type netBufferTypeInvalid struct{}

func (netBufferTypeInvalid) Error() string {
	return "a net buffer must be a ui8 array, such as var buffer [1024]ui8"
}

// netBufferView returns the bytes of the ui8 array value, in place in
// program memory, or nil after it raised the runtime error of a buffer that
// is not a ui8 array.
func netBufferView(prgrm *ast.CXProgram, cxValue *ast.CXValue) ([]byte, bool) {
	signature := cxValue.TypeSignature
	if signature.Type != ast.TypeArrayAtomic || signature.TypeGet(prgrm) != valuetypes.UI8 {
		ast.RuntimeFaultRaise(prgrm, netBufferTypeInvalid{})
		return nil, false
	}
	return prgrm.Memory[cxValue.Offset : cxValue.Offset+signature.ArraySizeGet(prgrm)], true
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
	count := networkbatch.NetUpdate(inputs[0].I32Get(prgrm))
	if count < 0 {
		ast.RuntimeFaultRaise(prgrm, networkbatch.NetReplayRecordMismatch{})
		return
	}
	outputs[0].I32Set(prgrm, count)
}

func OpNetReadyCount(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetReadyCount())
}

func OpNetReadyNext(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	socketIndex, trigger, entryIndex, detail := networkbatch.NetReadyNext()
	outputs[0].I32Set(prgrm, socketIndex)
	outputs[1].I32Set(prgrm, int32(trigger))
	outputs[2].I32Set(prgrm, entryIndex)
	outputs[3].I32Set(prgrm, detail)
}

func OpNetClock(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, networkbatch.NetClock())
}

func OpNetRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	outputs[0].I32Set(prgrm, networkbatch.NetRead(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer, inputs[3].I32Get(prgrm)))
}

func OpNetWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[1])
	if !valid {
		return
	}
	buffer = netBufferLength(buffer, inputs[2].I32Get(prgrm))
	outputs[0].I32Set(prgrm, networkbatch.NetWrite(inputs[0].I32Get(prgrm), buffer))
}

func OpNetClose(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, networkbatch.NetClose(inputs[0].I32Get(prgrm)))
}

func OpNetTimeoutSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, networkbatch.NetTimeoutSet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpNetTCPListen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetTCPListen(netAddress(prgrm, inputs)))
}

func OpNetTCPDial(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetTCPDial(netAddress(prgrm, inputs)))
}

func OpNetUDPListen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetUDPListen(netAddress(prgrm, inputs)))
}

func OpNetUDPDial(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetUDPDial(netAddress(prgrm, inputs)))
}

func OpNetUDPReadFrom(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	readSizeBytes, peer := networkbatch.NetUDPReadFrom(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer, inputs[3].I32Get(prgrm))
	outputs[0].I32Set(prgrm, readSizeBytes)
	outputs[1].I32Set(prgrm, peer)
}

func OpNetUDPWriteTo(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, valid := netBufferView(prgrm, &inputs[2])
	if !valid {
		return
	}
	buffer = netBufferLength(buffer, inputs[3].I32Get(prgrm))
	outputs[0].I32Set(prgrm, networkbatch.NetUDPWriteTo(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), buffer))
}

func OpNetUDPPeerResolve(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, networkbatch.NetUDPPeerResolve(netAddress(prgrm, inputs)))
}

// netAddress joins the host and port of inputs as Go's net package takes
// them, in the call pool of the net library.
func netAddress(prgrm *ast.CXProgram, inputs []ast.CXValue) []byte {
	pool := &NetLibrary.NetLibraryCallPool
	pool.StringPoolReset()
	address := networkbatch.NetAddressAppend(pool.StringPoolArenaFree(), inputs[0].StrBytesGet(prgrm), inputs[1].I32Get(prgrm))
	return pool.StringPoolBytes(pool.StringPoolIntern(address))
}

// NetLibraryState is the state the net library keeps in this package, its
// one global beside the sockets of networkbatch, see D139 on #412.
// NetLibraryCallPool holds the address of one opcode call and is reset when
// the call starts.
type NetLibraryState struct {
	NetLibraryCallPool stringpool.StringPool
}

// NetLibrary is the state of the net library.
var NetLibrary NetLibraryState
