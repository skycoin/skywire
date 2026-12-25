//go:build !unix || tinygo

// Package pty pkg/pty/cli_input_other.go c3-vis-pty
package pty

import (
	"context"
	"io"
)

// inputStops says inputCopy ends with its context.
const inputStops = false

// inputCopy copies the terminal's keys to w. It cannot be stopped while it
// waits for one.
func inputCopy(_ context.Context, w io.Writer, r io.Reader) {
	_, _ = io.Copy(w, r) //nolint:errcheck
}
