//go:build js

// Package cliutil cmd/skywire-cli/commands/util/ncraw_terminal_js.go c4-vis-cli
package cliutil

import (
	"io"

	"github.com/0magnet/bottle/proc"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// ncRawTerminalOpen puts the terminal the shell gave this command in raw mode
// and returns its keys. Without one, standard input is read as it comes.
func ncRawTerminalOpen() (keys io.Reader, restore func(), err error) {
	terminal, found := proc.Term()
	if !found {
		return cmdutil.Stdin(), func() {}, nil
	}
	terminal.SetRaw(true)
	return terminal, func() { terminal.SetRaw(false) }, nil
}

// ncStdinTerminal tells whether someone types the input of this command.
func ncStdinTerminal() bool {
	_, found := proc.Term()
	return found
}
