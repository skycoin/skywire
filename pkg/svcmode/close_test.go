// Package svcmode pkg/svcmode/close_test.go c3-vis-appsvc
package svcmode

import (
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// After Close the HTTP port can be used again, as a restart of the service does.
func TestCloseFreesTheHTTPPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	for range 2 {
		h, err := Start(t.Context(), Config{Mode: ModeHTTP, HTTPAddr: addr, Handler: http.NotFoundHandler()})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			c, err := net.Dial("tcp", addr)
			if err == nil {
				c.Close() //nolint:errcheck,gosec
			}
			return err == nil
		}, 5*time.Second, 5*time.Millisecond)
		h.Close()
		h.Close()
		select {
		case err := <-h.Errors():
			t.Fatal(err)
		default:
		}
	}
}
