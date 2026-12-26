// Package commands cmd/apps/skysocks-client/commands/http_proxy_test.go c4-app-proxy
package commands

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// socksServe answers SOCKS5 CONNECT for a host name and joins it to target.
func socksServe(l net.Listener, target string, used *atomic.Int32) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close() //nolint:errcheck
			head := make([]byte, 3)
			if _, err := io.ReadFull(c, head); err != nil {
				return
			}
			c.Write([]byte{5, 0}) //nolint:errcheck,gosec
			req := make([]byte, 5)
			if _, err := io.ReadFull(c, req); err != nil {
				return
			}
			if _, err := io.ReadFull(c, make([]byte, int(req[4])+2)); err != nil {
				return
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				return
			}
			defer up.Close() //nolint:errcheck
			used.Add(1)
			c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}) //nolint:errcheck,gosec
			go io.Copy(up, c)                             //nolint:errcheck
			io.Copy(c, up)                                //nolint:errcheck,gosec
		}()
	}
}

// TestHTTPProxyUsesTheSocksListener: neither plain HTTP nor CONNECT may leave
// from this machine directly, which would show its own address to the site.
func TestHTTPProxyUsesTheSocksListener(t *testing.T) {
	answer := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }) //nolint:errcheck,gosec
	for _, tls := range []bool{false, true} {
		site, scheme := httptest.NewUnstartedServer(answer), "http"
		if tls {
			site.StartTLS()
			scheme = "https"
		} else {
			site.Start()
		}
		defer site.Close()

		var used atomic.Int32
		socks, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer socks.Close() //nolint:errcheck
		go socksServe(socks, site.Listener.Addr().String(), &used)

		free, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := free.Addr().String()
		require.NoError(t, free.Close())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go httpProxy(ctx, addr, socks.Addr().String(), logging.MustGetLogger("http_proxy_test"))
		require.Eventually(t, func() bool {
			c, err := net.Dial("tcp", addr)
			if err == nil {
				_ = c.Close() //nolint:errcheck
			}
			return err == nil
		}, 5*time.Second, 10*time.Millisecond)

		client := site.Client()
		tr := client.Transport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: addr})
		if tls {
			tr.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // the name is made up
		}
		client.Transport = tr
		resp, err := client.Get(scheme + "://site.invalid/")
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, "ok", string(body))
		require.EqualValues(t, 1, used.Load(), scheme)
	}
}
