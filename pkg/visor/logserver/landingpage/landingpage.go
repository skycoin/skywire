// Package landingpage pkg/visor/logserver/landingpage/landingpage.go c3-vis-core
// Landing page shared by the native log server and the wasm-visor. It imports only html and
// strings so both can use it.
package landingpage

import (
	"html"
	"strings"
)

// Render returns the landing page HTML for pk (hex, may be empty). Each link line is emitted
// verbatim inside a <pre> block.
func Render(pk string, links []string) string {
	var idHeader string
	if pk != "" {
		idHeader = `<p class="pk">public key: ` + html.EscapeString(pk) + `</p>`
	}
	return `<!doctype html><html><head><title>Skywire Visor</title>` +
		`<style>body{background:#000;color:#fff;font-family:monospace;padding:20px}a{color:#3399FF}a:visited{color:#FF00FF}` +
		`.pk{color:#5fd75f;word-break:break-all;margin:2px 0}</style>` +
		`</head><body><h2>Skywire Visor</h2>` + idHeader +
		`<pre>` + strings.Join(links, "\n") + `</pre></body></html>`
}
