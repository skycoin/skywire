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
func (prgrm *CXProgram) ProgramStdoutWriterOf() io.Writer {
	if prgrm.ProgramStdoutWriter != nil {
		return prgrm.ProgramStdoutWriter
	}
	return os.Stdout
}

// ProgramStderrWriterOf returns the writer the standard error of prgrm goes
// to: ProgramStderrWriter when the host set one, otherwise os.Stderr.
func (prgrm *CXProgram) ProgramStderrWriterOf() io.Writer {
	if prgrm.ProgramStderrWriter != nil {
		return prgrm.ProgramStderrWriter
	}
	return os.Stderr
}

// ProgramExitHalt ends the program with exitCode for os.Exit when the host
// keeps the process, and reports false when the process must exit instead.
func (prgrm *CXProgram) ProgramExitHalt(exitCode int32) bool {
	if !prgrm.ProgramExitHaltEnabled {
		return false
	}
	prgrm.ProgramExitCalled = true
	prgrm.ProgramExitCode = exitCode
	prgrm.ProgramHalted = true
	return true
}

// ProgramStopRequest asks the run of prgrm to stop. It may be called from
// any goroutine once the run plan of prgrm is built. It ends the wait of a
// net.Update. The old loop stops before its next step and vm at its next
// backward jump, and the run ends with valuetypes.CXRuntimeStopped.
func (prgrm *CXProgram) ProgramStopRequest() {
	prgrm.ProgramStopRequested.Store(true)
	programNetStop(prgrm)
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
