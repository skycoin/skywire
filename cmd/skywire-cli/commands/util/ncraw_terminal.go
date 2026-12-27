//go:build !js

// Package cliutil cmd/skywire-cli/commands/util/ncraw_terminal.go c4-vis-cli
package cliutil

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/term"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// ncRawTerminalOpen puts the terminal of the process in raw mode and returns
// its keys. A standard input that is no terminal, as in the phone app's shell,
// already gives each key unchanged.
func ncRawTerminalOpen() (keys io.Reader, restore func(), err error) {
	stdin := cmdutil.Stdin()
	file, ok := stdin.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return stdin, func() {}, nil
	}
	state, err := term.MakeRaw(int(file.Fd()))
	if err != nil {
		return nil, nil, fmt.Errorf("nc: raw terminal: %w", err)
	}
	return file, func() { _ = term.Restore(int(file.Fd()), state) }, nil //nolint:errcheck
}

// ncStdinTerminal tells whether someone types the input of this command.
func ncStdinTerminal() bool {
	file, ok := cmdutil.Stdin().(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}
