//go:build !nocxos

package fileopcodes

import (
	"sync"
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

// commandRunOutputTrimmed returns output cut to outputSizeMaxBytes bytes
// when outputSizeMaxBytes is above 0.
func commandRunOutputTrimmed(output []byte, outputSizeMaxBytes int32) []byte {
	if outputSizeMaxBytes > 0 && len(output) > int(outputSizeMaxBytes) {
		return output[:outputSizeMaxBytes]
	}
	return output
}
