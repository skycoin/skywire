// Package hostabiopcodes holds the old loop form of the commands of the CX
// host ABI, docs/CxHostAbi.md. Each opcode writes one struct.
package hostabiopcodes

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// HostAbiCommandRun runs a command of fixed size: the inputs go to the fields
// of its struct, and the outputs and the error come back from it.
func HostAbiCommandRun(prgrm *ast.CXProgram, commandType hostabi.CommandType, inputs []ast.CXValue, outputs []ast.CXValue) {
	command, taken := hostAbiCommandTake(prgrm, commandType, 0, outputs)
	if !taken {
		return
	}
	for index := range inputs {
		command.CommandFieldSet(hostabi.CommandHeaderSizeBytes+hostabi.CommandFieldSizeBytes*index, inputs[index].I64Get(prgrm))
	}
	hostAbiCommandFinish(prgrm, command, len(inputs), outputs)
}

// hostAbiCommandTake takes a struct. Without room for it, it sets the outputs
// to 0 and the error, the last output, and returns false.
func hostAbiCommandTake(prgrm *ast.CXProgram, commandType hostabi.CommandType, bytesCount int, outputs []ast.CXValue) (hostabi.Command, bool) {
	if prgrm.ProgramHostAbi == nil {
		ast.RuntimeFaultRaise(prgrm, hostAbiUnprepared{})
		return nil, false
	}
	command, taken := prgrm.ProgramHostAbi.ProgramStateCommandTake(commandType, bytesCount)
	if !taken {
		hostAbiErrorSet(prgrm, outputs, hostabi.CommandErrorRingFull)
	}
	return command, taken
}

func hostAbiErrorSet(prgrm *ast.CXProgram, outputs []ast.CXValue, commandError hostabi.CommandError) {
	for index := range outputs {
		outputs[index].I64Set(prgrm, 0)
	}
	outputs[len(outputs)-1].I64Set(prgrm, int64(commandError))
}

// hostAbiCommandFinish runs command, copies its outputs, the fields after
// inputCount, and its error out. False means that the program ended.
func hostAbiCommandFinish(prgrm *ast.CXProgram, command hostabi.Command, inputCount int, outputs []ast.CXValue) bool {
	if !prgrm.ProgramHostAbi.ProgramStateCommandRun(command, prgrm.Memory) {
		ast.RuntimeFaultRaise(prgrm, hostabi.CommandHostEnded{})
		return false
	}
	last := len(outputs) - 1
	for index := range last {
		outputs[index].I64Set(prgrm, command.CommandField(hostabi.CommandHeaderSizeBytes+hostabi.CommandFieldSizeBytes*(inputCount+index)))
	}
	outputs[last].I64Set(prgrm, int64(command.CommandErrorOf()))
	prgrm.ProgramHostAbi.ProgramStateCommandsReclaim()
	return true
}
