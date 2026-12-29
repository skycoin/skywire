// Package terminal holds the terminal library: the program arguments and
// the lines of standard input, which the old loop and the vm both read
// (decision D142), and the screen of a text interface, its size, cursor,
// colors and raw keys, through the backing Screen.
package terminal

import (
	"bufio"
	"io"
	"os"
	"strings"
)

// ArgPrefix starts the arguments cx passes to a program. Every form drops
// it, so cx program.cx ++5, ./program ++5 and ./program 5 all read 5.
const ArgPrefix = "++"

// ArgsSet makes args the arguments the program reads, without the name of
// the program or of cx.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (state *ProgramState) ArgsSet(args []string) {
	state.terminalArgs = make([][]byte, len(args))
	for index, arg := range args {
		state.terminalArgs[index] = []byte(strings.TrimPrefix(arg, ArgPrefix))
	}
}

// ArgCount returns the number of program arguments.
func (state *ProgramState) ArgCount() int32 {
	return int32(len(state.terminalArgs))
}

// ArgRead copies argument index into buffer and returns the bytes copied,
// or -1 when there is no such argument. A longer argument is cut to buffer.
func (state *ProgramState) ArgRead(index int32, buffer []byte) int32 {
	if index < 0 || int(index) >= len(state.terminalArgs) {
		return -1
	}
	return int32(copy(buffer, state.terminalArgs[index]))
}

// InputSet makes reader the standard input of the program and returns the
// buffered reader that read() of the old loop shares, so both read one
// stream.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (state *ProgramState) InputSet(reader io.Reader) *bufio.Reader {
	state.terminalInput = bufio.NewReader(reader)
	return state.terminalInput
}

// InputLineRead copies the next line of standard input into buffer without
// its new line or carriage return and returns the bytes copied, or -1 at the
// end of the input. The part of a line longer than buffer is dropped.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
// VIOLATION HOST-008: S, reads the stdin of the host.
// It needs the new command cx-host-abi.standard-input_bytes-read.
func (state *ProgramState) InputLineRead(buffer []byte) int32 {
	if state.terminalInput == nil {
		state.terminalInput = bufio.NewReader(os.Stdin)
	}
	copied := 0
	read := false
	for {
		chunk, err := state.terminalInput.ReadSlice('\n')
		read = read || len(chunk) > 0
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		for _, character := range chunk {
			if character != '\r' && copied < len(buffer) {
				buffer[copied] = character
				copied++
			}
		}
		if err != bufio.ErrBufferFull {
			if err != nil && !read {
				return -1
			}
			return int32(copied)
		}
	}
}
