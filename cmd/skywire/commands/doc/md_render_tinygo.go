//go:build tinygo

// Package doc cmd/skywire/commands/doc/md_render_tinygo.go c4-vis-cli
//
// The TinyGo build has no markdown renderer, so prose is served as escaped markdown.
package doc

import "html"

func mdToHTML(src []byte) []byte {
	return []byte("<pre>" + html.EscapeString(string(src)) + "</pre>")
}
