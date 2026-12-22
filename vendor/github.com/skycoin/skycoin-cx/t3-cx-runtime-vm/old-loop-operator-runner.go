package vm

// OldLoopOperatorRunner runs the native operator of the atomic operator
// atomicOperatorIndex, expression expressionIndex of MachineFunction, on the
// old loop for OpcodeOldLoopOperatorRun, with its operands in the frame at
// MachineFramePointer of machine, and may move the heap pointer. It returns
// StopReturn when the run goes on, or the stop that ends the run.
type OldLoopOperatorRunner func(machine *Machine, atomicOperatorIndex uint32, expressionIndex uint32) Stop
