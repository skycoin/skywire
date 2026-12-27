// Package cliutil cmd/skywire-cli/cliutil/terminal_text.go c4-vis-cli
package cliutil

import (
	"strings"
	"unicode"
)

// TerminalText replaces control characters except newline and tab in text from
// another person, as they could clear the screen or fake earlier output.
func TerminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return unicode.ReplacementChar
		}
		return r
	}, s)
}
