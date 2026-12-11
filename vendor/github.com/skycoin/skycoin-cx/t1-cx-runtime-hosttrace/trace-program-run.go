package hosttrace

// TraceProgramRun is one osproc run of a traced run. Its slices are valid
// only during TraceSink.TraceProgramRunWrite.
type TraceProgramRun struct {
	TraceProgramRunStartNano    int64
	TraceProgramRunDurationNano int64
	TraceProgramRunCommand      []byte
	TraceProgramRunDirectory    []byte
	// TraceProgramRunError is the osproc.RUN code, 0 when the command ran.
	TraceProgramRunError    int32
	TraceProgramRunExitCode int32
	// TraceProgramRunOutput is the standard output, or both outputs for
	// osproc.Run, which joins them.
	TraceProgramRunOutput []byte
	TraceProgramRunStderr []byte
}
