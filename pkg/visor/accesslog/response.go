// Package accesslog pkg/visor/accesslog/response.go c1-vis-core
package accesslog

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync/atomic"
)

// responseWriter counts what a handler sends. Unwrap lets
// http.ResponseController reach the real writer.
type responseWriter struct {
	http.ResponseWriter
	status int
	bytes  atomic.Int64
}

func (w *responseWriter) WriteHeader(code int) {
	// A 1xx is followed by the real status, except the upgrade's 101.
	if w.status == 0 && (code >= http.StatusOK || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes.Add(int64(n))
	return n, err
}

// ReadFrom keeps the real writer's own copy for a file.
func (w *responseWriter) ReadFrom(r io.Reader) (int64, error) {
	n, err := io.Copy(w.ResponseWriter, r)
	w.bytes.Add(n)
	return n, err
}

func (w *responseWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush() //nolint:errcheck
}

// Hijack counts what the upgraded connection sends, such as a WebSocket's.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return conn, rw, err
	}
	if w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return &hijackedConn{Conn: conn, sent: &w.bytes}, rw, nil
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// statusSent is the status the visitor got. The server sends 200 for a handler
// that set none, and 500 for one that panicked first.
func (w *responseWriter) statusSent(returned bool) int {
	switch {
	case w.status != 0:
		return w.status
	case returned:
		return http.StatusOK
	}
	return http.StatusInternalServerError
}

type hijackedConn struct {
	net.Conn
	sent *atomic.Int64
}

func (c *hijackedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.sent.Add(int64(n))
	return n, err
}
