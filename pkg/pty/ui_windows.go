//go:build windows

// Package pty pkg/pty/ui_windows.go c3-vis-pty
package pty

import (
	"golang.org/x/sys/windows"
)

// uiWinSize returns the initial window size and environment. The session decision stays in
// ui.go to be platform independent.
func (ui *UI) uiWinSize() (*WinSize, []string, error) {
	ws, err := NewWinSize(&windows.Coord{
		X: wsCols,
		Y: wsRows,
	})
	if err != nil {
		return nil, nil, err
	}
	// UI sessions use xterm-256color as they're accessed via web terminal
	return ws, []string{"TERM=xterm-256color"}, nil
}
