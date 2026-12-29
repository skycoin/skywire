package terminal

import (
	"bufio"
)

// ProgramState is the terminal library of one program: its arguments, its
// standard input and its screen. The zero value has no arguments, reads the
// standard input of the process and draws on ScreenStdout.
type ProgramState struct {
	terminalArgs   [][]byte
	terminalInput  *bufio.Reader
	terminalScreen Screen
	// terminalScreenHost is terminalScreen when a host gave it.
	terminalScreenHost Screen
	// terminalScreenInput holds the input bytes ScreenKeyRead has not decoded.
	terminalScreenInput []byte
}

// terminalScreenOf returns the screen ScreenSet gave, ScreenStdout before.
func (state *ProgramState) terminalScreenOf() Screen {
	if state.terminalScreen == nil {
		return ScreenStdout{}
	}
	return state.terminalScreen
}
