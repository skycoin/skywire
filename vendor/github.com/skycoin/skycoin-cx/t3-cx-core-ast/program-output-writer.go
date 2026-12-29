package ast

import (
	"io"
	"os"
)

// OsprocCommandRunFunction runs one osproc.Run: command in directory, its
// output cut to outputSizeMaxBytes bytes when outputSizeMaxBytes is above 0,
// given up after timeoutMilliseconds when timeoutMilliseconds is above 0.
type OsprocCommandRunFunction func(command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte)

// ProgramStdoutWriterOf returns the writer the standard output of prgrm goes
// to: ProgramStdoutWriter when the host set one, otherwise os.Stdout.
// VIOLATION HOST-086: S, falls back to the stdout of the host.
// It needs the new command cx-host-abi.standard-output_bytes-write.
func (prgrm *CXProgram) ProgramStdoutWriterOf() io.Writer {
	if prgrm.ProgramStdoutWriter != nil {
		return prgrm.ProgramStdoutWriter
	}
	return os.Stdout
}

// ProgramStderrWriterOf returns the writer the standard error of prgrm goes
// to: ProgramStderrWriter when the host set one, otherwise os.Stderr.
// VIOLATION HOST-087: S, falls back to the stderr of the host.
// It needs the new command cx-host-abi.standard-error_bytes-write.
func (prgrm *CXProgram) ProgramStderrWriterOf() io.Writer {
	if prgrm.ProgramStderrWriter != nil {
		return prgrm.ProgramStderrWriter
	}
	return os.Stderr
}

// ProgramExitHalt ends the run of prgrm with exitCode for os.Exit. The process
// goes on, and cx itself exits with the code of its run.
func (prgrm *CXProgram) ProgramExitHalt(exitCode int32) {
	prgrm.ProgramExitCalled = true
	prgrm.ProgramExitCode = exitCode
	prgrm.ProgramHalted = true
}

// ProgramStopRequest asks the run of prgrm to stop. It may be called from
// any goroutine once the run plan of prgrm is built. It ends the wait of a
// net.Update or of the clock. The old loop stops before its next step and vm at its next
// backward jump, and the run ends with valuetypes.CXRuntimeStopped.
func (prgrm *CXProgram) ProgramStopRequest() {
	prgrm.ProgramStopRequested.Store(true)
	programNetStop(prgrm)
	if prgrm.ProgramHostAbi != nil {
		prgrm.ProgramHostAbi.ProgramStateWaitEnd()
	}
}

// ProgramStopCheck reports whether the host asked prgrm to stop. When it
// did, it halts the old loop and sets ProgramStopped.
func (prgrm *CXProgram) ProgramStopCheck() bool {
	if !prgrm.ProgramStopRequested.Load() {
		return false
	}
	prgrm.ProgramStopped = true
	prgrm.ProgramHalted = true
	return true
}
