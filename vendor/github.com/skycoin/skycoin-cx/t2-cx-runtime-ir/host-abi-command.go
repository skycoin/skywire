package ir

import hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"

// opcodeHostAbiCommandTypes is the command of each host ABI opcode. Read only.
var opcodeHostAbiCommandTypes = [...]hostabi.CommandType{
	OpcodeHostAbiTestSumProduct - OpcodeHostAbiFirst:                hostabi.CommandTypeTestSumProduct,
	OpcodeHostAbiStringCreate - OpcodeHostAbiFirst:                  hostabi.CommandTypeStringCreate,
	OpcodeHostAbiStringReferenceRemove - OpcodeHostAbiFirst:         hostabi.CommandTypeStringReferenceRemove,
	OpcodeHostAbiBufferCreate - OpcodeHostAbiFirst:                  hostabi.CommandTypeBufferCreate,
	OpcodeHostAbiBufferReferenceAdd - OpcodeHostAbiFirst:            hostabi.CommandTypeBufferReferenceAdd,
	OpcodeHostAbiBufferReferenceRemove - OpcodeHostAbiFirst:         hostabi.CommandTypeBufferReferenceRemove,
	OpcodeHostAbiBufferBytesWrite - OpcodeHostAbiFirst:              hostabi.CommandTypeBufferBytesWrite,
	OpcodeHostAbiBufferBytesRead - OpcodeHostAbiFirst:               hostabi.CommandTypeBufferBytesRead,
	OpcodeHostAbiFileOpenRead - OpcodeHostAbiFirst:                  hostabi.CommandTypeFileOpenRead,
	OpcodeHostAbiFileOpenWrite - OpcodeHostAbiFirst:                 hostabi.CommandTypeFileOpenWrite,
	OpcodeHostAbiFileOpenAppend - OpcodeHostAbiFirst:                hostabi.CommandTypeFileOpenAppend,
	OpcodeHostAbiFileCreate - OpcodeHostAbiFirst:                    hostabi.CommandTypeFileCreate,
	OpcodeHostAbiFileClose - OpcodeHostAbiFirst:                     hostabi.CommandTypeFileClose,
	OpcodeHostAbiFileBytesRead - OpcodeHostAbiFirst:                 hostabi.CommandTypeFileBytesRead,
	OpcodeHostAbiFileBytesWrite - OpcodeHostAbiFirst:                hostabi.CommandTypeFileBytesWrite,
	OpcodeHostAbiFileSizeRead - OpcodeHostAbiFirst:                  hostabi.CommandTypeFileSizeRead,
	OpcodeHostAbiFileRemove - OpcodeHostAbiFirst:                    hostabi.CommandTypeFileRemove,
	OpcodeHostAbiClockMonotonicNanosecondsRead - OpcodeHostAbiFirst: hostabi.CommandTypeClockMonotonicNanosecondsRead,
	OpcodeHostAbiRandomI64Generate - OpcodeHostAbiFirst:             hostabi.CommandTypeRandomI64Generate,
	OpcodeHostAbiClockWallNanosecondsRead - OpcodeHostAbiFirst:      hostabi.CommandTypeClockWallNanosecondsRead,
	OpcodeHostAbiClockMonotonicNanosecondsWait - OpcodeHostAbiFirst: hostabi.CommandTypeClockMonotonicNanosecondsWait,
}

// OpcodeHostAbiCommandType returns the command of op, for which OpcodeHostAbi
// is true.
func OpcodeHostAbiCommandType(op Opcode) hostabi.CommandType {
	return opcodeHostAbiCommandTypes[op-OpcodeHostAbiFirst]
}

// imageCheckHostAbiOperands checks operands, the InstrN instructions after a fixed
// size command: an OpcodeCallArg for each input of its struct in order, then an
// OpcodeCallResult for each output or error the program takes.
func imageCheckHostAbiOperands(op Opcode, operands []Instr) bool {
	index := OpcodeHostAbiCommandType(op).CommandTypeIndex()
	inputCount := hostabi.CommandInputCountTable[index]
	outputsStart := uint32(hostabi.CommandHeaderSizeBytes + hostabi.CommandFieldSizeBytes*inputCount)
	if len(operands) < inputCount {
		return false
	}
	for i := range operands {
		in := &operands[i]
		if in.InstrN != hostabi.CommandFieldSizeBytes {
			return false
		}
		if i < inputCount {
			if in.InstrOpcode != OpcodeCallArg || in.InstrC != uint32(hostabi.CommandHeaderSizeBytes+hostabi.CommandFieldSizeBytes*i) {
				return false
			}
			continue
		}
		output := in.InstrA >= outputsStart && in.InstrA < uint32(hostabi.CommandSizeTable[index]) && in.InstrA%hostabi.CommandFieldSizeBytes == 0
		if in.InstrOpcode != OpcodeCallResult || !output && in.InstrA != hostabi.CommandErrorOffset {
			return false
		}
	}
	return true
}
