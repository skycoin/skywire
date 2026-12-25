//go:build windows

// Package pty pkg/pty/cli_windows.go c3-vis-pty
package pty

import (
	"github.com/ActiveState/termtest/conpty"
)

// terminalSize is the size of the process's console, or nil.
func terminalSize(...any) *WinSize {
	size, err := getSize()
	if err != nil || size.X == 0 || size.Y == 0 {
		return nil
	}
	return terminalSizeOf(size.X, size.Y)
}

func (cli *CLI) prepareStdin() (restore func(), err error) {
	return conpty.InitTerminal(true)
}
