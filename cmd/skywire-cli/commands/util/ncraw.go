// Package cliutil cmd/skywire-cli/commands/util/ncraw.go c4-vis-cli
package cliutil

import (
	"bytes"
	"errors"
	"io"
	"net"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// ncRawDisconnectKey is Ctrl-], as in telnet.
const ncRawDisconnectKey = 0x1d

// ncRawScreenRestore leaves the alternate screen, and turns the cursor, the
// line wrap and the plain text style on again.
const ncRawScreenRestore = "\x1b[?1049l\x1b[?25h\x1b[?7h\x1b[0m"

// ncSpliceRaw makes the terminal of the process the terminal of conn, until
// conn closes or Ctrl-] is typed.
func ncSpliceRaw(conn net.Conn) error {
	keys, restore, err := ncRawTerminalOpen()
	if err != nil {
		return err
	}
	defer restore()
	stdout := cmdutil.Stdout()
	defer io.WriteString(stdout, ncRawScreenRestore) //nolint:errcheck

	done := make(chan error, 2)
	go func() { done <- ncRawKeysCopy(conn, keys) }()
	go func() {
		_, err := io.Copy(stdout, conn)
		done <- err
	}()
	// The read of the keys cannot be stopped, so only the first end counts.
	err = <-done
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// ncRawKeysCopy copies keys to conn up to ncRawDisconnectKey or the end.
func ncRawKeysCopy(conn io.Writer, keys io.Reader) error {
	buffer := make([]byte, 256)
	for {
		count, err := keys.Read(buffer)
		typed, _, disconnect := bytes.Cut(buffer[:count], []byte{ncRawDisconnectKey})
		if len(typed) > 0 {
			if _, writeErr := conn.Write(typed); writeErr != nil {
				return writeErr
			}
		}
		if disconnect || errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
