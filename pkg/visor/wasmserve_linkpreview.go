// Package visor pkg/visor/wasmserve_linkpreview.go c3-vis-core
package visor

import (
	"bytes"
	"net/http"
	"strings"
)

const linkPreviewOriginPlaceholder = "__OG_ORIGIN__"

// linkPreviewTags are what chat apps read to build a link card. Image URLs
// must be absolute, so the origin is filled in per request.
const linkPreviewTags = `<meta name="description" content="Skywire, the decentralized internet. A visor that runs in your browser.">
<meta property="og:site_name" content="Skywire">
<meta property="og:type" content="website">
<meta property="og:title" content="Skywire">
<meta property="og:description" content="Skywire, the decentralized internet. A visor that runs in your browser.">
<meta property="og:image" content="` + linkPreviewOriginPlaceholder + `/og-skywire-card.jpg">
<meta property="og:image:width" content="1280">
<meta property="og:image:height" content="640">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="Skywire">
<meta name="twitter:description" content="Skywire, the decentralized internet. A visor that runs in your browser.">
<meta name="twitter:image" content="` + linkPreviewOriginPlaceholder + `/og-skywire-card.jpg">
`

// withLinkPreview adds the link preview tags after the page title.
func withLinkPreview(page []byte) []byte {
	const title = "<title>skywire</title>\n"
	return bytes.Replace(page, []byte(title), []byte(title+linkPreviewTags), 1)
}

// linkPreviewOrigin fills in the origin the request arrived on.
func linkPreviewOrigin(page []byte, r *http.Request) []byte {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return bytes.ReplaceAll(page, []byte(linkPreviewOriginPlaceholder), []byte(scheme+"://"+r.Host))
}
