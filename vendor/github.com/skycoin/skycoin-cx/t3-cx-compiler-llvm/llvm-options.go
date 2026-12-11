package llvm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// Options holds what the emitted code prints and returns, which the caller
// takes from the vm and its printer so a native run prints what vm prints.
type Options struct {
	// StopCodes is the exit code of each stop, as vm.StopExitCodes.
	StopCodes [StopCount]int32
	// StopLines is the first line vm prints for each stop, without the
	// error header, as printer.VmErrorPrint writes it.
	StopLines [StopCount]StopLineText
	// AssertCode is the exit code after a failed test.
	AssertCode int32
	// FallbackOnly calls the runtime function of every scalar opcode, also
	// of one with a template, to check the two against each other.
	FallbackOnly bool
	// Debug adds DWARF debug information: a subprogram per function, the
	// source line of each instruction, and the name and type of each
	// variable kept in an alloca.
	Debug bool
	// RefusalLine, when set, is the line main prints before it ends with
	// RefusalCode, without running the program: the loader of cx refuses a
	// program that uses a system library its run does not enable (D119).
	RefusalLine valuetypes.RuntimeErrorLineText
	RefusalCode int32
	// EntryName names the function that runs the program, main when it is
	// empty. A TinyGo program, which has its own main, calls it by this name.
	EntryName EntryFunctionName
	// StackBytes is the native stack a recursive program may use below the
	// frame of its entry. 0 leaves it to the runtime, see cx_rt_stack_start.
	StackBytes uint64
	// StackGuard makes a function in or reaching a cycle of calls check the
	// native stack pointer at entry (D143). Off by default, requirement 14.
	StackGuard bool
}
