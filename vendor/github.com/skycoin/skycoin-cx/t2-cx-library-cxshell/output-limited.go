//go:build !(tinygo && js)

package cxshell

import (
	"io"
	"sync"
	"sync/atomic"
)

// outputLimited passes writes on until its limit and then fails them.
type outputLimited struct {
	outputLimitedWriter  io.Writer
	outputLimitedLeft    int
	outputLimitedReached atomic.Bool
	outputLimitedLock    sync.Mutex
}

func (output *outputLimited) Write(buffer []byte) (int, error) {
	output.outputLimitedLock.Lock()
	defer output.outputLimitedLock.Unlock()
	if len(buffer) > output.outputLimitedLeft {
		written, err := output.outputLimitedWriter.Write(buffer[:output.outputLimitedLeft])
		output.outputLimitedLeft = 0
		output.outputLimitedReached.Store(true)
		if err != nil {
			return written, err
		}
		return written, errOutputLimit
	}
	output.outputLimitedLeft -= len(buffer)
	return output.outputLimitedWriter.Write(buffer)
}
