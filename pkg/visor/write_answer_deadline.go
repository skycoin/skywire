// Package visor pkg/visor/write_answer_deadline.go c3-vis-core
package visor

import (
	"net/http"
	"time"
)

// writeAnswerTimeout is above the time of the slowest write. A handler can still set its own.
const writeAnswerTimeout = 90 * time.Second

// writeAnswerDeadline replaces the server's short WriteTimeout for a write. A server that closes
// without an answer makes the browser send the POST again, so the write runs twice.
func writeAnswerDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeAnswerTimeout)) //nolint:errcheck // the WriteTimeout still applies
		}
		next.ServeHTTP(w, r)
	})
}
