package vm

// Stop says why a run returned.
type Stop uint32

const (
	// StopReturn is the entry function returning.
	StopReturn Stop = iota
	// StopOutputFull asks the caller to drain MachineOutput, then Resume.
	StopOutputFull
	// StopTestFailed is a failed test. MachineTestFailures counts it and
	// TestDescriptionBytes returns its description. The caller prints it, then Resume.
	StopTestFailed
	// StopDivideByZero is an integer division or modulo by zero.
	StopDivideByZero
	// StopStackOverflow is a frame that does not fit in the stack, or a
	// call nested deeper than ir.ImageCallDepthMax.
	StopStackOverflow
	// StopOpcodeInvalid is an opcode the machine does not run.
	StopOpcodeInvalid
	// StopIndexNegative is an array index below 0, which the old loop
	// rejects in types.I32ToPtrCast.
	StopIndexNegative
	// StopAddressInvalid is a computed address or a str outside the stack,
	// the data segment and the heap.
	StopAddressInvalid
	// StopOutputFlush asks the caller to write MachineOutput and wait until
	// it is written, the flush of the program, then Resume (decision D142).
	StopOutputFlush
	// StopIndexOutOfRange is an array index at or past the length of the
	// array, the error the old loop gives for a slice index.
	StopIndexOutOfRange
	// StopCipherHashStateInvalid is a cipher hash state handle that names
	// no taken state.
	StopCipherHashStateInvalid
	// StopCipherHashStateTableFull is a new cipher hash state when every
	// state is taken.
	StopCipherHashStateTableFull
	// StopNetReplayRecordMismatch is a net update the replay record does not
	// hold, or one that names a socket the program did not open.
	StopNetReplayRecordMismatch
	// StopHeapExhausted is an allocation past the heap cap, the out of memory
	// error of the old loop. MachineHeapRequest holds the bytes it asked for.
	StopHeapExhausted
	// StopStrParseInvalid is a str that string.ParseDecimalI32,
	// string.ParseDecimalI64 or string.ParseFloatF64 cannot parse, the
	// runtime error the old loop raises with the code CXRuntimeError.
	StopStrParseInvalid
	// StopProgramExit is os.Exit. MachineExitCode holds its code, which the host
	// exits with once the output is written.
	StopProgramExit
	// StopProgramStopped is a run its host stopped through MachineStopRequested,
	// seen at a backward jump. It prints nothing.
	StopProgramStopped
	// StopOldLoopOperatorFault is a runtime error an operator raised on the
	// old loop through OpcodeOldLoopOperatorRun. The program holds its record.
	StopOldLoopOperatorFault
	// StopFunctionValueNil is f(x) for a function value f that names no
	// function, as one never assigned (skycoin-cx#895).
	StopFunctionValueNil
	// StopHostAbiEnded is a command after which the host of the host ABI ended
	// the program, as a replay does when the program differs from the record.
	StopHostAbiEnded
	// StopTimeWait is a wait for a time on the clock. MachineHostAbi has the rest
	// of it. Resume waits for that rest, so a caller may also wait itself first.
	StopTimeWait
	// StopCount is one past the last Stop.
	StopCount
)
