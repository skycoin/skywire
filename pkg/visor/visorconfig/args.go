// Package visorconfig pkg/visor/visorconfig/args.go c3-vis-core
// Renders each app's Args as one shell-like string in the config file, for hand editing.
// Code keeps []string, and array-form old configs still load.
package visorconfig

import (
	"fmt"
	"strings"

	appspec "github.com/skycoin/skywire/pkg/app/appserver/spec"
)

// appsList wraps []appspec.AppConfig to rewrite Args between string and []string. It uses
// the wasm-clean spec package so this package builds under js.
type appsList []appspec.AppConfig

// SplitArgs is the exported splitArgs, for callers that tokenize like the on-disk config.
func SplitArgs(s string) ([]string, error) {
	return splitArgs(s)
}

// splitArgs splits a shell-like string, honoring quotes, with backslash escapes only in
// double quotes. No expansion or substitution. It round-trips joinArgs.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inDouble, inSingle := false, false
	inToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inDouble:
			if c == '\\' && i+1 < len(s) {
				cur.WriteByte(s[i+1])
				i++
				continue
			}
			if c == '"' {
				inDouble = false
				continue
			}
			cur.WriteByte(c)
		case inSingle:
			if c == '\'' {
				inSingle = false
				continue
			}
			cur.WriteByte(c)
		default:
			switch c {
			case ' ', '\t', '\n':
				if inToken {
					out = append(out, cur.String())
					cur.Reset()
					inToken = false
				}
			case '"':
				inDouble = true
				inToken = true
			case '\'':
				inSingle = true
				inToken = true
			default:
				cur.WriteByte(c)
				inToken = true
			}
		}
	}
	if inDouble || inSingle {
		return nil, fmt.Errorf("unclosed quote in args")
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, nil
}

// joinArgs renders tokens as a shell-like string, double-quoting those with whitespace or
// quotes and escaping " and \.
func joinArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, len(args))
	for i, a := range args {
		switch {
		case a == "":
			parts[i] = `""`
		case strings.ContainsAny(a, " \t\n\"'\\"):
			esc := strings.ReplaceAll(a, `\`, `\\`)
			esc = strings.ReplaceAll(esc, `"`, `\"`)
			parts[i] = `"` + esc + `"`
		default:
			parts[i] = a
		}
	}
	return strings.Join(parts, " ")
}
