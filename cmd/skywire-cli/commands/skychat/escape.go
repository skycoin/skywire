// Package cliskychat cmd/skywire-cli/commands/skychat/escape.go c4-vis-cli
//
// Helpers that keep `skychat listen` and `skychat group listen` at one line per message,
// since monitor harnesses and log aggregators treat each stdout line as a separate event.
package cliskychat

import (
	"strings"
)

// escapeForOneLine writes newlines and carriage returns as literal `\n` and `\r`.
// Backslashes are escaped first, so the result is reversible.
func escapeForOneLine(s string) string {
	if s == "" {
		return s
	}
	if !strings.ContainsAny(s, "\\\n\r") {
		return s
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
	return b.String()
}
