// Package dmsgdisc pkg/services/dmsgdisc/restart_test.go c3-vis-appsvc
package dmsgdisc

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/services"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close() //nolint:errcheck
	return l.Addr().String()
}

// The service can run again on the same ports right after it stopped.
func TestRunAgainOnTheSamePorts(t *testing.T) {
	cfg := &Config{Common: services.Common{Addr: freeAddr(t), MetricsAddr: freeAddr(t), Testing: true}}
	answers := func(url string) bool {
		resp, err := http.Get("http://" + url) //nolint:gosec
		if err != nil {
			return false
		}
		resp.Body.Close() //nolint:errcheck,gosec
		return true
	}
	for range 3 {
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- (&service{cfg: cfg, log: testLog()}).Run(ctx) }()
		require.Eventually(t, func() bool { return answers(cfg.Addr+"/health") && answers(cfg.MetricsAddr+"/metrics") },
			10*time.Second, 10*time.Millisecond)
		stop()
		require.NoError(t, <-done)
		require.False(t, answers(cfg.Addr+"/health"), "stopped means the port is closed")
	}
}
