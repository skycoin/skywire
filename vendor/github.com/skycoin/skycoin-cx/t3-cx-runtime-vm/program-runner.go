package vm

// ProgramRunner runs command in directory as osproc.Run does and returns its
// run error, exit code and output, valid until the next call.
type ProgramRunner func(command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte)
