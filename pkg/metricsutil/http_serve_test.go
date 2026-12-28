// Package metricsutil pkg/metricsutil/http_serve_test.go c0-com-http
package metricsutil

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// A taken address does not end the process, and is served once it is free.
func TestMetricsWaitForTheAddress(t *testing.T) {
	metricsBindRetry = 10 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ServeHTTPMetrics(ctx, logging.MustGetLogger("test"), addr)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, l.Close())
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + addr + "/metrics") //nolint:gosec
		if err != nil {
			return false
		}
		resp.Body.Close() //nolint:errcheck,gosec
		return true
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	require.Eventually(t, func() bool {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			l.Close() //nolint:errcheck,gosec
		}
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
}
