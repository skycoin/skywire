//go:build !nocxos

// VIOLATION HOST-122: P, starts a process of the host and waits for it in goroutines. It needs the new command
// cx-host-abi.executable_start.

package fileopcodes

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-core-hosttrace"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// OpOsprocRun is osproc.Run(command str, maxSize i32, timeoutMs i32, dir str)
// (runError i32, exitCode i32, output str): runs command in dir and returns
// its standard output and standard error together.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsprocRun(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	runError, exitCode, output := OsprocProgramCommandRun(prgrm, inputs[0].StrBytesGet(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), inputs[3].StrBytesGet(prgrm))
	outputs[0].I32Set(prgrm, runError)
	outputs[1].I32Set(prgrm, exitCode)
	outputs[2].StrBytesSet(prgrm, output)
}

// OsprocProgramCommandRun runs osproc.Run for prgrm on both loops: by its
// ProgramOsprocCommandRun when the host set one, its output cut to
// outputSizeMaxBytes, otherwise by starting a process as OsprocRunBytes does.
// The trace records either the same way.
func OsprocProgramCommandRun(prgrm *ast.CXProgram, command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte) {
	return osprocRunTraced(prgrm, prgrm.ProgramOsprocCommandRun, command, outputSizeMaxBytes, timeoutMilliseconds, directory)
}

// OsprocRunBytes runs osproc.Run on the bytes of its inputs by starting a
// process. The output is valid until the next run.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OsprocRunBytes(command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte) {
	return osprocRunTraced(nil, nil, command, outputSizeMaxBytes, timeoutMilliseconds, directory)
}

// osprocRunTraced runs osproc.Run for prgrm with run, or starts a process
// when run is nil, and writes it to the trace sink of prgrm when there is
// one. prgrm is nil for OsprocRunBytes, which has no trace.
// The output is cut to outputSizeMaxBytes bytes when outputSizeMaxBytes is above 0.
func osprocRunTraced(prgrm *ast.CXProgram, run ast.OsprocCommandRunFunction, command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte) {
	var sink hosttrace.TraceSink
	var pool *stringpool.StringPool
	var words []stringpool.StringGid
	if prgrm != nil {
		sink = prgrm.ProgramOsprocTraceSink
		pool, words = &prgrm.ProgramOsprocCallPool, prgrm.ProgramOsprocCommandWords
	} else if run == nil {
		pool = new(stringpool.StringPool)
	}
	var start time.Time
	if sink != nil {
		start = time.Now()
	}
	if run == nil {
		runError, exitCode, output, words = osprocRunBytes(pool, words, command, outputSizeMaxBytes, timeoutMilliseconds, directory)
	} else {
		runError, exitCode, output = run(command, outputSizeMaxBytes, timeoutMilliseconds, directory)
	}
	if prgrm != nil {
		prgrm.ProgramOsprocCommandWords = words
	}
	if outputSizeMaxBytes > 0 && len(output) > int(outputSizeMaxBytes) {
		output = output[:outputSizeMaxBytes]
	}
	if sink == nil {
		return runError, exitCode, output
	}
	sink.TraceProgramRunWrite(&hosttrace.TraceProgramRun{TraceProgramRunStartNano: start.UnixNano(), TraceProgramRunDurationNano: int64(time.Since(start)), TraceProgramRunCommand: command, TraceProgramRunDirectory: directory, TraceProgramRunError: runError, TraceProgramRunExitCode: exitCode, TraceProgramRunOutput: output})
	return runError, exitCode, output
}

// osprocRunBytes is OsprocRunBytes without the trace, splitting the command
// into pool and words, which it returns for the next call.
// VIOLATION STRHOT-137: B, the command words and directory to exec.Command as views of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func osprocRunBytes(pool *stringpool.StringPool, words []stringpool.StringGid, command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte, wordsKept []stringpool.StringGid) {
	runError = OsprocRunSuccess

	pool.StringPoolReset()
	words, closed := osprocCommandSplit(pool, command, words[:0])
	if !closed || len(words) == 0 {
		runError = OsprocRunEmptyCommand
		if !closed {
			runError = OsprocRunStartFailed
		}
		return runError, 0, nil, words
	}
	dir := pool.StringPoolBytes(pool.StringPoolIntern(directory))
	args := make([]string, len(words))
	for i, word := range words {
		text := pool.StringPoolBytes(word)
		args[i] = unsafe.String(unsafe.SliceData(text), len(text))
	}

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = unsafe.String(unsafe.SliceData(dir), len(dir))
	out := &commandRunOutput{commandRunOutputLimit: int(max(0, outputSizeMaxBytes))}
	cmd.Stdout = out
	cmd.Stderr = out

	timeoutNanoseconds := time.Duration(math.MaxInt64)
	if timeoutMilliseconds > 0 {
		timeoutNanoseconds = time.Duration(timeoutMilliseconds) * time.Millisecond
	}

	if err := cmd.Start(); err != nil {
		runError = OsprocRunStartFailed
	} else {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()

		select {
		case <-time.After(timeoutNanoseconds):
			if killError := cmd.Process.Kill(); killError != nil && !errors.Is(killError, os.ErrProcessDone) {
				runError = OsprocRunWaitFailed
			} else {
				runError = OsprocRunTimeout
			}
		case err := <-done:
			if err != nil {
				if exiterr, ok := err.(*exec.ExitError); ok {
					// WaitStatus has ExitStatus on both Unix and Windows.
					if status, ok := exiterr.Sys().(syscall.WaitStatus); ok {
						exitCode = int32(status.ExitStatus())
					}
				} else {
					runError = OsprocRunWaitFailed
				}
			}
		}
	}

	return runError, exitCode, out.commandRunOutputBytesRead(), words
}

// osprocCommandSplit splits a osproc.Run command into words at spaces, tabs and
// line ends, interns each in pool and appends its Gid to words. Single or
// double quotes group a word. Backslashes are literal, so Windows paths need
// no escaping. No shell runs, so there are no variables, globs or pipes. It
// returns false for an unterminated quote.
func osprocCommandSplit(pool *stringpool.StringPool, command []byte, words []stringpool.StringGid) ([]stringpool.StringGid, bool) {
	var word []byte
	inWord := false
	var quote byte
	for _, c := range command {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word = append(word, c)
			}
		case c == '\'' || c == '"':
			if !inWord {
				word = pool.StringPoolArenaFree()
			}
			quote = c
			inWord = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				words = append(words, pool.StringPoolIntern(word))
				inWord = false
			}
		default:
			if !inWord {
				word = pool.StringPoolArenaFree()
			}
			word = append(word, c)
			inWord = true
		}
	}
	if quote != 0 {
		return words, false
	}
	if inWord {
		words = append(words, pool.StringPoolIntern(word))
	}
	return words, true
}
