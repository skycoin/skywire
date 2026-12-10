//go:build !nocxos

package fileopcodes

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-runtime-hosttrace"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// CommandRunTag is the tag of a process handle, see docs/GidVariants.md.
const CommandRunTag uint8 = gidtag.CommandRun

// CommandRunRoom is the number of processes osproc.RunStart keeps at once.
const CommandRunRoom = 16

// The Gid layout of t1-cx-core-objmodel, bits 0 to 31 the index, 32 to 55
// the generation and 56 to 63 the tag.
const (
	commandRunGidGenerationShift = 32
	commandRunGidTagShift        = 56
	commandRunGenerationMax      = 0xFFFFFF
)

// commandRunOutput keeps the first commandRunOutputLimit bytes a process
// writes to one stream, all of them when the limit is 0, and drops the rest.
type commandRunOutput struct {
	commandRunOutputLock  sync.Mutex
	commandRunOutputBytes []byte
	commandRunOutputLimit int
}

// Write keeps what fits under the limit and reports every byte written, so
// the process never blocks on a full stream.
func (output *commandRunOutput) Write(written []byte) (int, error) {
	output.commandRunOutputLock.Lock()
	defer output.commandRunOutputLock.Unlock()
	kept := written
	if output.commandRunOutputLimit > 0 {
		room := output.commandRunOutputLimit - len(output.commandRunOutputBytes)
		kept = kept[:max(0, min(room, len(kept)))]
	}
	output.commandRunOutputBytes = append(output.commandRunOutputBytes, kept...)
	return len(written), nil
}

// commandRunOutputBytesRead returns what the stream kept.
func (output *commandRunOutput) commandRunOutputBytesRead() []byte {
	output.commandRunOutputLock.Lock()
	defer output.commandRunOutputLock.Unlock()
	return output.commandRunOutputBytes
}

// commandRunSlot is one process of osproc.RunStart. commandRunDone is closed
// when the process has ended and its streams are read, after
// commandRunWaitError is set.
type commandRunSlot struct {
	commandRunUsed       bool
	commandRunGeneration uint32
	commandRunCommand    *exec.Cmd
	commandRunDone       chan struct{}
	commandRunWaitError  error
	commandRunStdout     commandRunOutput
	commandRunStderr     commandRunOutput
}

func commandRunSlotsMake() []commandRunSlot {
	slots := make([]commandRunSlot, CommandRunRoom)
	for i := range slots {
		slots[i].commandRunGeneration = 1
	}
	return slots
}

// commandRunGid is the handle of slot index at generation.
func commandRunGid(index int, generation uint32) int64 {
	return int64(uint64(CommandRunTag)<<commandRunGidTagShift | uint64(generation)<<commandRunGidGenerationShift | uint64(uint32(index)))
}

// commandRunSlotOf returns the slot of gid, nil for a gid that names no
// running or unwaited process.
func commandRunSlotOf(gid int64) *commandRunSlot {
	if uint8(uint64(gid)>>commandRunGidTagShift) != CommandRunTag {
		return nil
	}
	index := uint64(uint32(gid))
	if index >= uint64(len(osprocCommandRunSlots)) {
		return nil
	}
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	slot := &osprocCommandRunSlots[index]
	if !slot.commandRunUsed || uint32(uint64(gid)>>commandRunGidGenerationShift)&commandRunGenerationMax != slot.commandRunGeneration {
		return nil
	}
	return slot
}

// commandRunSlotRelease frees slot for the next process with a new
// generation, so its old handle names nothing.
func commandRunSlotRelease(slot *commandRunSlot) {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	generation := slot.commandRunGeneration + 1
	if generation > commandRunGenerationMax {
		generation = 1
	}
	stdout := slot.commandRunStdout.commandRunOutputBytes[:0]
	stderr := slot.commandRunStderr.commandRunOutputBytes[:0]
	*slot = commandRunSlot{commandRunGeneration: generation}
	slot.commandRunStdout.commandRunOutputBytes = stdout
	slot.commandRunStderr.commandRunOutputBytes = stderr
}

// commandRunSlotTake marks the first free slot taken and returns its index,
// -1 when every slot is taken.
func commandRunSlotTake() int {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	for i := range osprocCommandRunSlots {
		if !osprocCommandRunSlots[i].commandRunUsed {
			osprocCommandRunSlots[i].commandRunUsed = true
			return i
		}
	}
	return -1
}

// commandRunSlotReturn frees a slot commandRunSlotTake took for a process
// that did not start. Its generation stays, as no handle named it.
func commandRunSlotReturn(slot *commandRunSlot) {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	slot.commandRunUsed = false
}

// commandRunSupported reports whether this build can start a process.
// js/wasm and wasip1 have no process to start.
func commandRunSupported() bool {
	return runtime.GOOS != "js" && runtime.GOOS != "wasip1"
}

// commandRunMake splits command into words as osproc.Run does and returns
// the command that runs it in dir, or the osproc.RUN code of why there is none.
// The words are copied out of the call pool, so the command outlives the call.
// VIOLATION STRHOT-368: B, the command words and directory to exec.Command as Go strings, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func commandRunMake(prgrm *ast.CXProgram, command *ast.CXValue, dir *ast.CXValue) (*exec.Cmd, int32) {
	pool := &prgrm.ProgramOsprocCallPool
	pool.StringPoolReset()
	words, closed := osprocCommandSplit(pool, command.StrBytesGet(prgrm), prgrm.ProgramOsprocCommandWords[:0])
	prgrm.ProgramOsprocCommandWords = words
	if !closed {
		return nil, OsprocRunStartFailed
	}
	if len(words) == 0 {
		return nil, OsprocRunEmptyCommand
	}
	args := make([]string, len(words))
	for i, word := range words {
		args[i] = string(pool.StringPoolBytes(word))
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = string(dir.StrBytesGet(prgrm))
	return cmd, OsprocRunSuccess
}

// commandRunExitCode returns the exit code of a process that Wait ended with
// err, and the osproc.RUN code of a wait that failed.
func commandRunExitCode(err error) (exitCode int32, runError int32) {
	if err == nil {
		return 0, OsprocRunSuccess
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		if status, ok := exitError.Sys().(syscall.WaitStatus); ok {
			return int32(status.ExitStatus()), OsprocRunSuccess
		}
		return int32(exitError.ExitCode()), OsprocRunSuccess
	}
	return 0, OsprocRunWaitFailed
}

// commandRunWaitTimed waits for done, at most timeoutMilliseconds when it is
// above 0, and kills cmd when the time runs out. It reports whether the time
// ran out.
func commandRunWaitTimed(cmd *exec.Cmd, done chan struct{}, timeoutMilliseconds int32) bool {
	if timeoutMilliseconds <= 0 {
		<-done
		return false
	}
	timer := time.NewTimer(time.Duration(timeoutMilliseconds) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		return false
	case <-timer.C:
		if killError := cmd.Process.Kill(); killError != nil {
			<-done
			return false
		}
		<-done
		return true
	}
}

// commandRunOutputTrimmed returns output cut to outputSizeMaxBytes bytes
// when outputSizeMaxBytes is above 0.
func commandRunOutputTrimmed(output []byte, outputSizeMaxBytes int32) []byte {
	if outputSizeMaxBytes > 0 && len(output) > int(outputSizeMaxBytes) {
		return output[:outputSizeMaxBytes]
	}
	return output
}

// OpOsprocRunOutputSplit is osproc.RunOutputSplit(command str, maxSize i32,
// timeoutMs i32, dir str) (runError i32, exitCode i32, stdout str, stderr
// str): osproc.Run with the standard output and the standard error of the
// command apart.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsprocRunOutputSplit(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var stdout, stderr bytes.Buffer
	sink := prgrm.ProgramOsprocTraceSink
	var start time.Time
	if sink != nil {
		start = time.Now()
	}
	runError, exitCode := int32(OsprocRunUnsupported), int32(0)
	if commandRunSupported() {
		runError, exitCode = commandRunBlocking(prgrm, inputs, &stdout, &stderr)
	}
	outputSizeMaxBytes := inputs[1].I32Get(prgrm)
	stdoutBytes, stderrBytes := commandRunOutputTrimmed(stdout.Bytes(), outputSizeMaxBytes), commandRunOutputTrimmed(stderr.Bytes(), outputSizeMaxBytes)
	if sink != nil {
		sink.TraceProgramRunWrite(&hosttrace.TraceProgramRun{TraceProgramRunStartNano: start.UnixNano(), TraceProgramRunDurationNano: int64(time.Since(start)), TraceProgramRunCommand: inputs[0].StrBytesGet(prgrm), TraceProgramRunDirectory: inputs[3].StrBytesGet(prgrm), TraceProgramRunError: runError, TraceProgramRunExitCode: exitCode, TraceProgramRunOutput: stdoutBytes, TraceProgramRunStderr: stderrBytes})
	}
	outputs[0].I32Set(prgrm, runError)
	outputs[1].I32Set(prgrm, exitCode)
	outputs[2].StrBytesSet(prgrm, stdoutBytes)
	outputs[3].StrBytesSet(prgrm, stderrBytes)
}

// commandRunBlocking runs the command of osproc.RunOutputSplit to its end or its
// timeout, its streams into stdout and stderr.
func commandRunBlocking(prgrm *ast.CXProgram, inputs []ast.CXValue, stdout *bytes.Buffer, stderr *bytes.Buffer) (runError int32, exitCode int32) {
	cmd, runError := commandRunMake(prgrm, &inputs[0], &inputs[3])
	if cmd == nil {
		return runError, 0
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return OsprocRunStartFailed, 0
	}
	done := make(chan struct{})
	var waitError error
	go func() {
		waitError = cmd.Wait()
		close(done)
	}()
	if commandRunWaitTimed(cmd, done, inputs[2].I32Get(prgrm)) {
		return OsprocRunTimeout, 0
	}
	exitCode, runError = commandRunExitCode(waitError)
	return runError, exitCode
}

// OpOsprocRunStart is osproc.RunStart(command str, maxSize i32, dir str) (runError
// i32, handle i64): starts the command in dir without waiting for it. Each
// stream keeps its first maxSize bytes, all of them when maxSize is 0, for
// osproc.RunWait. The handle is 0 when runError is not osproc.RUN_SUCCESS.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsprocRunStart(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	runError, gid := commandRunStart(prgrm, inputs)
	outputs[0].I32Set(prgrm, runError)
	outputs[1].I64Set(prgrm, gid)
}

func commandRunStart(prgrm *ast.CXProgram, inputs []ast.CXValue) (int32, int64) {
	if !commandRunSupported() {
		return OsprocRunUnsupported, 0
	}
	index := commandRunSlotTake()
	if index < 0 {
		return OsprocRunTableFull, 0
	}
	slot := &osprocCommandRunSlots[index]
	cmd, runError := commandRunMake(prgrm, &inputs[0], &inputs[2])
	if cmd == nil {
		commandRunSlotReturn(slot)
		return runError, 0
	}
	limit := max(0, int(inputs[1].I32Get(prgrm)))
	slot.commandRunStdout.commandRunOutputLimit = limit
	slot.commandRunStderr.commandRunOutputLimit = limit
	cmd.Stdout = &slot.commandRunStdout
	cmd.Stderr = &slot.commandRunStderr
	if err := cmd.Start(); err != nil {
		commandRunSlotReturn(slot)
		return OsprocRunStartFailed, 0
	}
	slot.commandRunCommand = cmd
	slot.commandRunDone = make(chan struct{})
	go func(slot *commandRunSlot, cmd *exec.Cmd, done chan struct{}) {
		slot.commandRunWaitError = cmd.Wait()
		close(done)
	}(slot, cmd, slot.commandRunDone)
	return OsprocRunSuccess, commandRunGid(index, slot.commandRunGeneration)
}

// OpOsprocRunPoll is osproc.RunPoll(handle i64) (running bool, runError i32): whether
// the process of handle still runs, and osproc.RUN_HANDLE_INVALID for a handle
// that names no process.
func OpOsprocRunPoll(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	running, runError := false, int32(OsprocRunGidInvalid)
	if slot := commandRunSlotOf(inputs[0].I64Get(prgrm)); slot != nil {
		runError = OsprocRunSuccess
		select {
		case <-slot.commandRunDone:
		default:
			running = true
		}
	}
	outputs[0].BoolSet(prgrm, running)
	outputs[1].I32Set(prgrm, runError)
}

// OpOsprocRunKill is osproc.RunKill(handle i64) (runError i32): kills the process of
// handle. A process that has ended is no failure, and osproc.RUN_WAIT_FAILED is
// a kill the system refuses. The handle stays valid for osproc.RunWait.
func OpOsprocRunKill(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	runError := int32(OsprocRunGidInvalid)
	if slot := commandRunSlotOf(inputs[0].I64Get(prgrm)); slot != nil {
		runError = OsprocRunSuccess
		select {
		case <-slot.commandRunDone:
		default:
			// A process that ends before the kill makes Kill fail, which is no failure.
			if killError := slot.commandRunCommand.Process.Kill(); killError != nil && !errors.Is(killError, os.ErrProcessDone) {
				runError = OsprocRunWaitFailed
			}
		}
	}
	outputs[0].I32Set(prgrm, runError)
}

// OpOsprocRunWait is osproc.RunWait(handle i64, timeoutMs i32) (runError i32,
// exitCode i32, stdout str, stderr str): waits for the process of handle, at
// most timeoutMs milliseconds when above 0, after which it kills it and
// returns osproc.RUN_TIMEOUT. It frees the handle, unless the handle names no
// process, osproc.RUN_HANDLE_INVALID.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsprocRunWait(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	slot := commandRunSlotOf(inputs[0].I64Get(prgrm))
	if slot == nil {
		outputs[0].I32Set(prgrm, OsprocRunGidInvalid)
		outputs[1].I32Set(prgrm, 0)
		outputs[2].StrBytesSet(prgrm, nil)
		outputs[3].StrBytesSet(prgrm, nil)
		return
	}
	runError, exitCode := int32(OsprocRunTimeout), int32(0)
	if !commandRunWaitTimed(slot.commandRunCommand, slot.commandRunDone, inputs[1].I32Get(prgrm)) {
		exitCode, runError = commandRunExitCode(slot.commandRunWaitError)
	}
	outputs[0].I32Set(prgrm, runError)
	outputs[1].I32Set(prgrm, exitCode)
	outputs[2].StrBytesSet(prgrm, slot.commandRunStdout.commandRunOutputBytesRead())
	outputs[3].StrBytesSet(prgrm, slot.commandRunStderr.commandRunOutputBytesRead())
	commandRunSlotRelease(slot)
}

// OpOsprocEnvironmentVariableRead is osproc.EnvironmentVariableRead(name str) (value
// str, found bool): the value of the environment variable name of the cx
// process, and false when it is not set. Under js/wasm it reads what the
// host gave the Go runtime, every variable of Node and none in a browser.
// VIOLATION STRHOT-369: B, os.LookupEnv takes the name as a Go string and gives the value as one, #412.
func OpOsprocEnvironmentVariableRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	variableNameBytes := inputs[0].StrBytesGet(prgrm)
	variableText, found := "", false
	if len(variableNameBytes) > 0 && bytes.IndexByte(variableNameBytes, '=') < 0 && bytes.IndexByte(variableNameBytes, 0) < 0 {
		variableText, found = os.LookupEnv(unsafe.String(unsafe.SliceData(variableNameBytes), len(variableNameBytes)))
	}
	outputs[0].StrBytesSet(prgrm, unsafe.Slice(unsafe.StringData(variableText), len(variableText)))
	outputs[1].BoolSet(prgrm, found)
}
