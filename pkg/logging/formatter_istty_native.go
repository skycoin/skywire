//go:build !js

// Package logging pkg/logging/formatter_istty_native.go c0-com-log
package logging

import (
	"io"
	"os"
	"sync"

	"golang.org/x/term"
)

// terminalFiles are pipes whose reader shows what it reads in a terminal.
var terminalFiles sync.Map // *os.File -> struct{}

// TerminalFileAdd marks f, a pipe, as shown in a terminal, so a logger that
// writes to it colors its lines like one that writes to a terminal.
func TerminalFileAdd(f *os.File) { terminalFiles.Store(f, struct{}{}) }

// TerminalFileRemove undoes TerminalFileAdd.
func TerminalFileRemove(f *os.File) { terminalFiles.Delete(f) }

func (f *TextFormatter) checkIfTerminal(w io.Writer) bool {
	switch v := w.(type) {
	case stderrWriter:
		return f.checkIfTerminal(Stderr())
	case *os.File:
		if _, ok := terminalFiles.Load(v); ok {
			return true
		}
		return term.IsTerminal(int(v.Fd())) //nolint:gosec
	case interface{ Unwrap() io.Writer }:
		// A wrapper, such as cmdutil's for an in-process run's stderr, is a
		// terminal when what it writes to is one.
		return f.checkIfTerminal(v.Unwrap())
	default:
		return false
	}
}
