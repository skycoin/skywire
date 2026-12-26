//go:build !windows && !(js && wasm)

// Package pty pkg/pty/ui_unix.go c3-vis-pty
package pty

import (
	"github.com/creack/pty"
)

// uiWinSize returns the initial window size and environment. The session decision stays in
// ui.go to be platform independent.
func (ui *UI) uiWinSize() (*WinSize, []string, error) {
	winSize, err := NewWinSize(&pty.Winsize{Rows: wsRows, Cols: wsCols})
	if err != nil {
		return nil, nil, err
	}
	// UI sessions use xterm-256color as they're accessed via web terminal
	return winSize, []string{"TERM=xterm-256color"}, nil
}
