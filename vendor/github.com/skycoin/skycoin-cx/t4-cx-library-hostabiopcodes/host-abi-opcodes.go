package hostabiopcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

func OpTestSumProduct(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeTestSumProduct, inputs, outputs)
}

// OpStringCreate is string_create(text str) (string i64, error i64).
func OpStringCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	text := inputs[0].StrBytesGet(prgrm)
	command, taken := hostAbiCommandTake(prgrm, hostabi.CommandTypeStringCreate, len(text), outputs)
	if !taken {
		return
	}
	command.CommandFieldSet(hostabi.StringCreateByteCountOffset, int64(len(text)))
	copy(command[hostabi.StringCreateBytesOffset:], text)
	hostAbiCommandFinish(prgrm, command, 1, outputs)
}

func OpStringReferenceRemove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeStringReferenceRemove, inputs, outputs)
}

func OpBufferCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeBufferCreate, inputs, outputs)
}

func OpBufferReferenceAdd(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeBufferReferenceAdd, inputs, outputs)
}

func OpBufferReferenceRemove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeBufferReferenceRemove, inputs, outputs)
}

// OpBufferBytesWrite is buffer_bytes_write(buffer i64, start i64, count i64, bytes)
// (error i64), with the bytes in a ui8 array or slice.
func OpBufferBytesWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	command, content := hostAbiBytesCommandTake(prgrm, hostabi.CommandTypeBufferBytesWrite, inputs, outputs)
	if command == nil {
		return
	}
	copy(command[hostabi.BufferBytesWriteBytesOffset:], content)
	hostAbiCommandFinish(prgrm, command, 3, outputs)
}

// OpBufferBytesRead is buffer_bytes_read(buffer i64, start i64, count i64, bytes)
// (error i64). An error leaves the bytes of the program as they were.
func OpBufferBytesRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	command, content := hostAbiBytesCommandTake(prgrm, hostabi.CommandTypeBufferBytesRead, inputs, outputs)
	if command == nil {
		return
	}
	if hostAbiCommandFinish(prgrm, command, 3, outputs) && command.CommandErrorOf() == hostabi.CommandErrorNone {
		copy(content, command[hostabi.BufferBytesReadBytesOffset:])
	}
}

// hostAbiBytesCommandTake takes a command with the inputs buffer, start, count
// and bytes. It returns the count bytes in program memory, or a nil command.
func hostAbiBytesCommandTake(prgrm *ast.CXProgram, commandType hostabi.CommandType, inputs []ast.CXValue, outputs []ast.CXValue) (hostabi.Command, []byte) {
	signature := inputs[3].TypeSignature
	var content []byte
	switch {
	case signature.TypeGet(prgrm) == valuetypes.UI8 && signature.Type == ast.TypeArrayAtomic:
		content = prgrm.Memory[inputs[3].Offset : inputs[3].Offset+signature.ArraySizeGet(prgrm)]
	case signature.TypeGet(prgrm) == valuetypes.UI8 && signature.Type == ast.TypeSliceAtomic:
		content = inputs[3].SliceBytesGet(prgrm)
	default:
		ast.RuntimeFaultRaise(prgrm, hostAbiBytesTypeInvalid{})
		return nil, nil
	}
	count := inputs[2].I64Get(prgrm)
	if count < 0 || count > int64(len(content)) {
		hostAbiErrorSet(prgrm, outputs, hostabi.CommandErrorRange)
		return nil, nil
	}
	command, taken := hostAbiCommandTake(prgrm, commandType, int(count), outputs)
	if !taken {
		return nil, nil
	}
	for index := range 3 {
		command.CommandFieldSet(hostabi.CommandHeaderSizeBytes+hostabi.CommandFieldSizeBytes*index, inputs[index].I64Get(prgrm))
	}
	return command, content[:count]
}

// OpClockMonotonicNanosecondsRead and OpClockWallNanosecondsRead belong to the
// library clock, as time.UnixNano does.
func OpClockMonotonicNanosecondsRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeClockMonotonicNanosecondsRead, inputs, outputs)
}

func OpClockWallNanosecondsRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeClockWallNanosecondsRead, inputs, outputs)
}

// OpRandomI64Generate belongs to the library random, as i64.rand does.
func OpRandomI64Generate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeRandomI64Generate, inputs, outputs)
}

// OpClockMonotonicNanosecondsWait belongs to the library clock, as time.Sleep.
func OpClockMonotonicNanosecondsWait(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	HostAbiCommandRun(prgrm, hostabi.CommandTypeClockMonotonicNanosecondsWait, inputs, outputs)
	prgrm.ProgramTimeWaitRun()
}
