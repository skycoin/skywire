// Package httputil pkg/httputil/peer_content.go c0-com-http
package httputil

import "net/http"

// PeerContentHeaders marks a response whose body came from another person, so a
// browser runs no script from it as a page of this server.
func PeerContentHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
}
