// Package cliskychat cmd/skywire-cli/commands/skychat/escape.go c4-vis-cli
//
// Helpers that keep `skychat listen` and `skychat group listen` at one line per message,
// since monitor harnesses and log aggregators treat each stdout line as a separate event.
package cliskychat

import (
	"strings"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

// escapeForOneLine writes backslashes, newlines and carriage returns as `\\`, `\n` and `\r`,
// which is reversible, and replaces other control characters.
func escapeForOneLine(s string) string {
	if !strings.ContainsAny(s, "\\\n\r") {
		return internal.TerminalText(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	return internal.TerminalText(b.String())
}
