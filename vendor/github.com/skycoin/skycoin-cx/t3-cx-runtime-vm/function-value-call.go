package vm

import (
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// functionValueCall runs OpcodeFunctionValueCall, the call of the function
// whose CXFunctionGid is functionGid, with its frame at the stack pointer, where
// OpcodeCallFrame zeroed the parameterBytes of its inputs and outputs and
// OpcodeCallArg wrote the inputs (skycoin-cx#895). The loop resumes in the
// callee, and its OpcodeReturn comes back after this instruction.
func (machine *Machine) functionValueCall(functionGid int64, parameterBytes uint32) Stop {
	image := machine.MachineImage
	function := objmodel.GidIndex(functionGid)
	if functionGid == 0 || uint64(function) >= uint64(len(image.ImageFuncs)) || len(image.ImageFuncs[function].FuncCode) == 0 ||
		image.ImageFuncs[function].FuncFrameSizeBytes < parameterBytes {
		return machine.slowStop(StopFunctionValueNil)
	}
	callee := &image.ImageFuncs[function]
	sp := machine.MachineStackPointer
	if machine.MachineDepth+1 >= ir.ImageCallDepthMax || uint64(sp)+uint64(callee.FuncFrameSizeBytes) > uint64(image.ImageStackSizeBytes) {
		return machine.slowStop(StopStackOverflow)
	}
	memoryZero(machine.MachineMemory, sp+parameterBytes, callee.FuncFrameSizeBytes-parameterBytes)
	machine.MachineFrames[machine.MachineDepth] = Frame{FrameFunction: machine.MachineFunction, FramePc: machine.MachinePc + 1, FramePointer: machine.MachineFramePointer}
	machine.MachineDepth++
	machine.MachineFunction = function
	machine.MachineFramePointer = sp
	machine.MachineStackPointer = sp + callee.FuncFrameSizeBytes
	machine.machineResumePc = 0
	return stopSlow
}
