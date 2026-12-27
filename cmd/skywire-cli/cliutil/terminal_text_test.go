// Package cliutil cmd/skywire-cli/cliutil/terminal_text_test.go c4-vis-cli
package cliutil

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTerminalText(t *testing.T) {
	require.Equal(t, "a\nb\tc é 🚀", TerminalText("a\nb\tc é 🚀"))
	require.Equal(t, "\uFFFD[2J\uFFFD]0;x\uFFFD", TerminalText("\x1b[2J\x1b]0;x\a"))
	require.Equal(t, "\uFFFD\uFFFD\uFFFD31m", TerminalText("\r\x7f\u009b31m"))
	require.Equal(t, "\uFFFD31m", TerminalText("\x9b31m"), "a lone byte is a control code on an 8-bit terminal")
}
