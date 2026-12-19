package proxyfront

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/armon/go-socks5"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"
)

// front runs one listener serving SOCKS5 and HTTP proxy requests. Every name
// resolves locally and every dial goes to target, so a reply proves the
// request went through the shared dial path.
func front(t *testing.T, target string) string {
	t.Helper()
	conf := &socks5.Config{
		Resolver: stubResolver{},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, target)
		},
	}
	srv, err := socks5.New(conf)
	require.NoError(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	sl := Split(l, func(c net.Conn) { ServeHTTP(ctx, c, SOCKSDial(conf.Resolver, conf.Dial)) })
	t.Cleanup(func() { cancel(); _ = sl.Close() }) //nolint:errcheck
	go srv.Serve(sl)                               //nolint:errcheck
	return l.Addr().String()
}

type stubResolver struct{}

func (stubResolver) Resolve(ctx context.Context, _ string) (context.Context, net.IP, error) {
	return ctx, net.IPv4(127, 0, 0, 1), nil
}

// httpOrigin answers every request with its Host and path.
func httpOrigin(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s", r.Host, r.URL.Path) //nolint:errcheck,gosec // test origin, plain text
	})}
	t.Cleanup(func() { _ = srv.Close() }) //nolint:errcheck
	go srv.Serve(l)                       //nolint:errcheck
	return l.Addr().String()
}

func TestSOCKS5StillServed(t *testing.T) {
	addr := front(t, httpOrigin(t))
	d, err := proxy.SOCKS5("tcp", addr, nil, proxy.Direct)
	require.NoError(t, err)
	c := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, n, a string) (net.Conn, error) { return d.Dial(n, a) }}}
	resp, err := c.Get("http://site.dmsg/socks")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "site.dmsg /socks", string(b))
}

func TestHTTPAbsoluteURL(t *testing.T) {
	addr := front(t, httpOrigin(t))
	pu, err := url.Parse("http://" + addr)
	require.NoError(t, err)
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	for _, path := range []string{"/one", "/two"} {
		resp, err := c.Get("http://site.skynet" + path)
		require.NoError(t, err)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close() //nolint:errcheck
		require.Equal(t, "site.skynet "+path, string(b))
	}
}

func TestHTTPConnect(t *testing.T) {
	addr := front(t, httpOrigin(t))
	c, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	_, err = io.WriteString(c, "CONNECT site.dmsg:80 HTTP/1.1\r\nHost: site.dmsg:80\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	_, err = io.WriteString(c, "GET /tunnel HTTP/1.1\r\nHost: site.dmsg\r\nConnection: close\r\n\r\n")
	require.NoError(t, err)
	resp, err = http.ReadResponse(br, nil)
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "site.dmsg /tunnel", string(b))
}

// TestHTTPConnectHalfClose: a client that sends, then half-closes, must still
// get the reply an origin writes only after seeing EOF.
func TestHTTPConnectHalfClose(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() }) //nolint:errcheck
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		b, _ := io.ReadAll(c)                                //nolint:errcheck // a short read still gets echoed
		_, _ = io.WriteString(c, strings.ToUpper(string(b))) //nolint:errcheck
		_ = c.Close()                                        //nolint:errcheck
	}()

	addr := front(t, l.Addr().String())
	c, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	_, err = io.WriteString(c, "CONNECT echo.test:9 HTTP/1.1\r\nHost: echo.test:9\r\n\r\n")
	require.NoError(t, err)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	_, err = io.WriteString(c, "ping")
	require.NoError(t, err)
	require.NoError(t, c.(*net.TCPConn).CloseWrite())
	b, err := io.ReadAll(br)
	require.NoError(t, err)
	require.Equal(t, "PING", string(b))
}

func TestHTTPDialFailureIs502(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	dead := l.Addr().String()
	require.NoError(t, l.Close())

	addr := front(t, dead)
	pu, err := url.Parse("http://" + addr)
	require.NoError(t, err)
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := c.Get("http://gone.dmsg/")
	require.NoError(t, err)
	_ = resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusBadGateway, resp.StatusCode)
}

// An origin that drains whatever the proxy sends upstream, so an
// over-sized upload reaches the body cap instead of deadlocking on a
// full socket buffer.
func drainingOrigin(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) //nolint:errcheck
		w.WriteHeader(http.StatusOK)
	})}
	t.Cleanup(func() { _ = srv.Close() }) //nolint:errcheck
	go srv.Serve(l)                       //nolint:errcheck
	return l.Addr().String()
}

// A forwarded plain-HTTP request past the body cap is answered 413
// and never relays (security review of mobile 0.0.16, L5).
func TestHTTPBodyTooLarge(t *testing.T) {
	addr := front(t, drainingOrigin(t))
	up, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer up.Close() //nolint:errcheck

	// The refusal fires on the declared Content-Length, before the
	// proxy reads any body bytes, so the headers alone carry the case.
	req := fmt.Sprintf("POST http://site.dmsg/upload HTTP/1.1\r\nHost: site.dmsg\r\nContent-Length: %d\r\n\r\n", maxHTTPBody+1024)
	_, err = up.Write([]byte(req))
	require.NoError(t, err)

	resp, err := http.ReadResponse(bufio.NewReader(up), nil)
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
}

// Connections past the client cap are closed at accept, while the
// earlier connections keep their slots (security review of mobile
// 0.0.16, L5).
func TestProxyClientCap(t *testing.T) {
	addr := front(t, httpOrigin(t))

	conns := make([]net.Conn, 0, maxProxyClients+1)
	defer func() {
		for _, c := range conns {
			_ = c.Close() //nolint:errcheck
		}
	}()
	for range maxProxyClients + 1 {
		c, err := net.Dial("tcp", addr)
		require.NoError(t, err)
		// A SOCKS5 first byte: the conn sniffs as SOCKS5 and holds a
		// slot for as long as no one serves it.
		_, err = c.Write([]byte{socks5Version})
		require.NoError(t, err)
		conns = append(conns, c)
	}

	// The last conn went past the cap and was closed by the server
	// (read fails rather than timing out; the pending write makes the
	// close land as a reset). The others stay open: their reads time
	// out.
	last := conns[maxProxyClients]
	require.NoError(t, last.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err := last.Read(make([]byte, 1))
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the conn past the cap was never closed")

	for _, c := range conns[:maxProxyClients] {
		require.NoError(t, c.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
		_, err := c.Read(make([]byte, 1))
		require.ErrorIs(t, err, os.ErrDeadlineExceeded, "a conn holding a slot must stay open")
	}
}
