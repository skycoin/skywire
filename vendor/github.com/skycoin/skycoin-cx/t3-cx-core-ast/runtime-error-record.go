package ast

import (
	"runtime/debug"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// RuntimeErrorRecord is a runtime error of the old loop as data. The loop
// fills it without building text and the printer package prints it after
// the loop has returned, see #413.
type RuntimeErrorRecord struct {
	// RuntimeErrorRecordRaised is set once a runtime error ended the loop.
	RuntimeErrorRecordRaised bool
	// RuntimeErrorRecordCode is the CX exit code, a CX_RUNTIME_* or CXAssert.
	RuntimeErrorRecordCode int
	// RuntimeErrorRecordPanicValue is the value the panic carried. A Go
	// runtime error formats its own message only when it is printed.
	RuntimeErrorRecordPanicValue interface{}
	// RuntimeErrorRecordCall is the call stack position of the failure.
	RuntimeErrorRecordCall valuetypes.Pointer
	// RuntimeErrorRecordLine is the expression index in that call.
	RuntimeErrorRecordLine int
	// RuntimeErrorRecordStackPrint is false for a stack overflow at the
	// entry point, which prints no call stack.
	RuntimeErrorRecordStackPrint bool
	// RuntimeErrorRecordAssertLine is set by panicIf, which prints the line
	// and the message in RuntimeErrorRecordAssertTextPointer before the error.
	RuntimeErrorRecordAssertLine bool
	// RuntimeErrorRecordAssertTextPointer is the heap offset of the CX string.
	RuntimeErrorRecordAssertTextPointer valuetypes.Pointer
	// RuntimeErrorRecordBackstop is set when a Go panic reached the recover
	// of the run boundary. A runtime error is raised, never a panic, so it is a bug.
	RuntimeErrorRecordBackstop bool
}

// RuntimeErrorDescriptionText describes a runtime error after the name of
// its error code.
type RuntimeErrorDescriptionText string

// ErrorString returns the name of the CX error code, CX_RUNTIME_ERROR for a
// code it does not know.
func ErrorString(code int) opcodetable.CXErrorCodeName {
	if codeName, found := opcodetable.ErrorStrings[code]; found {
		return codeName
	}
	return opcodetable.ErrorStrings[valuetypes.CXRuntimeError]
}

// ErrorBytes returns the bytes of ErrorString(code) from a table built once,
// for the opcode that writes them to a str without a Go string (#412).
func ErrorBytes(code int) []byte {
	if text, found := errorBytesTable[code]; found {
		return text
	}
	return errorBytesTable[valuetypes.CXRuntimeError]
}

var errorBytesTable = errorBytesTableMake()

func errorBytesTableMake() map[int][]byte {
	table := make(map[int][]byte, len(opcodetable.ErrorStrings))
	for code, text := range opcodetable.ErrorStrings {
		table[code] = []byte(text)
	}
	return table
}

// RuntimeOutOfMemory is the panic value of an allocation of
// RuntimeOutOfMemoryRequest bytes that does not fit the heap cap. Its
// message is what the runtime error prints.
type RuntimeOutOfMemory struct {
	RuntimeOutOfMemoryRequest uint64
	// RuntimeOutOfMemoryTaken is the heap pointer, garbage included, as the
	// collector runs only between two steps.
	RuntimeOutOfMemoryTaken valuetypes.Pointer
	RuntimeOutOfMemoryCap   valuetypes.Pointer
}

func (outOfMemory RuntimeOutOfMemory) Error() string {
	return "out of memory: " + strconv.FormatUint(outOfMemory.RuntimeOutOfMemoryRequest, 10) + " bytes requested with " +
		strconv.FormatUint(uint64(outOfMemory.RuntimeOutOfMemoryTaken), 10) + " taken do not fit the heap cap of " +
		strconv.FormatUint(uint64(outOfMemory.RuntimeOutOfMemoryCap), 10) + " bytes, raise it with -heap-max"
}

func errorCode(r interface{}) int {
	switch v := r.(type) {
	case int:
		return int(v)
	case RuntimeStackOverflow:
		return valuetypes.CXRuntimeStackOverflowError
	case RuntimeOutOfMemory:
		return valuetypes.CXRuntimeHeapExhaustedError
	case RuntimeLibraryDisabled, RuntimeExtensionLibraryDisabled:
		return valuetypes.CXRuntimeLibraryDisabled
	case RuntimeOpcodeUnlinked:
		return valuetypes.CXRuntimeNotImplemented
	case RuntimeStepLimit:
		return valuetypes.CXRuntimeStepLimit
	default:
		return valuetypes.CXRuntimeError
	}
}

// runtimeErrorRecordSet records the panic value r with the call the program
// stopped in. stackPrint is false for an overflow at the entry point.
func runtimeErrorRecordSet(prgrm *CXProgram, r interface{}, stackPrint bool, defaultError int) {
	call := prgrm.CallStack[prgrm.CallStackTop]
	code := errorCode(r)
	if code == valuetypes.CXRuntimeError {
		code = defaultError
	}

	record := &prgrm.RuntimeError
	record.RuntimeErrorRecordRaised = true
	record.RuntimeErrorRecordCode = code
	record.RuntimeErrorRecordPanicValue = r
	record.RuntimeErrorRecordCall = prgrm.CallStackTop
	record.RuntimeErrorRecordLine = call.ExpressionIndex
	record.RuntimeErrorRecordStackPrint = stackPrint

	// The Go stack of the panic exists only here, so it is printed here.
	if prgrm.ProgramDebugGoStack {
		debug.PrintStack()
	}
}

// RuntimeError is deferred at the run boundary as the last resort backstop.
// The old loop raises runtime errors with RuntimeFaultRaise and returns, so
// a panic that reaches it is a bug. It is recorded as a runtime error with
// RuntimeErrorRecordBackstop set, so the host keeps running.
func RuntimeError(prgrm *CXProgram) {
	if r := recover(); r != nil {
		if !prgrm.RuntimeError.RuntimeErrorRecordRaised {
			runtimeErrorRecordSet(prgrm, r, true, valuetypes.CXRuntimeError)
		}
		prgrm.RuntimeError.RuntimeErrorRecordBackstop = true
	}
}

// RuntimeFaultRaise records the runtime error value on prgrm, as a panic with
// value did, and the old loop stops after the current step. A second fault
// of the same step is dropped, so the first one is reported.
func RuntimeFaultRaise(prgrm *CXProgram, fault interface{}) {
	if prgrm.RuntimeError.RuntimeErrorRecordRaised {
		return
	}
	runtimeErrorRecordSet(prgrm, fault, true, valuetypes.CXRuntimeError)
}

// RuntimeFaultStackOverflowRaise records a stack overflow. callPush never
// pushes a frame that does not fit, so the caller is the current call. Only
// the entry frame leaves the pointer past the stack, and it prints no stack.
func RuntimeFaultStackOverflowRaise(prgrm *CXProgram) {
	if prgrm.RuntimeError.RuntimeErrorRecordRaised {
		return
	}
	runtimeErrorRecordSet(prgrm, RuntimeStackOverflow{}, prgrm.Stack.Pointer <= prgrm.ProgramStackSizeOf(), valuetypes.CXRuntimeStackOverflowError)
}

// RuntimeFaultRaised is true once a runtime error ended the run of prgrm.
func (prgrm *CXProgram) RuntimeFaultRaised() bool {
	return prgrm.RuntimeError.RuntimeErrorRecordRaised
}

// RuntimeIntegerDivideByZero is the value of an integer division or
// modulo by zero, which prints as the Go runtime error did.
type RuntimeIntegerDivideByZero struct{}

func (RuntimeIntegerDivideByZero) Error() string {
	return "runtime error: integer divide by zero"
}

// RuntimeAddressInvalid is the value of a str or pointer read outside
// program memory, which only a damaged state or image can hold.
type RuntimeAddressInvalid struct{}

func (RuntimeAddressInvalid) Error() string {
	return "address outside program memory"
}

// RuntimeTypeUnknown is the value of an operand of a type the opcode does
// not handle, which only a damaged state or image can hold.
type RuntimeTypeUnknown struct{}

func (RuntimeTypeUnknown) Error() string {
	return "type is not known"
}

// RuntimeStackOverflow is the value of a call that does not fit the stack.
type RuntimeStackOverflow struct{}

func (RuntimeStackOverflow) Error() string {
	return opcodetable.StackOverflowError
}

// RuntimeStepLimit is the value of a run that reached its step limit, the
// step_limit of a chain spec, see docs/Chain.md.
type RuntimeStepLimit struct {
	RuntimeStepLimitSteps uint64
}

func (stepLimit RuntimeStepLimit) Error() string {
	return "step limit of " + strconv.FormatUint(stepLimit.RuntimeStepLimitSteps, 10) + " steps reached"
}
