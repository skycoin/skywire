//go:build !tinygo

// Package doc cmd/skywire/commands/doc/md_render.go c4-vis-cli
package doc

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	ghtml "github.com/yuin/goldmark/renderer/html"
)

// mdToHTML renders markdown the way `skywire cli reward rules --html` already
// does, so the two agree on what markdown means here.
func mdToHTML(src []byte) []byte {
	var buf bytes.Buffer
	md := goldmark.New(
		goldmark.WithExtensions(extension.Strikethrough, extension.Table),
		// Heading anchors let links reach a section, which the desk needs to open the pairing
		// procedure.
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(ghtml.WithUnsafe()),
	)
	if err := md.Convert(src, &buf); err != nil {
		return []byte("<pre>" + err.Error() + "</pre>")
	}
	return buf.Bytes()
}
