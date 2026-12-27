// Package tcpproxy pkg/tcpproxy/http.go c2-net-transport
package tcpproxy

import (
	"context"
	"net"
	"net/http"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
)

// closeWait is how long requests in progress may still run once ctx has ended.
const closeWait = 3 * time.Second

// ListenAndServe serves handler on addr, accepting the PROXY header, until ctx ends. The
// listener is closed when it returns.
func ListenAndServe(ctx context.Context, addr string, handler http.Handler) error {
	return Serve(ctx, &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	})
}

// Serve is ListenAndServe for a server with its own timeouts. It returns nil when ctx ended.
func Serve(ctx context.Context, srv *http.Server) error {
	addr := srv.Addr
	if addr == "" {
		addr = ":http"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	proxyListener := &proxyproto.Listener{Listener: ln, ConnPolicy: optionalProxyHeader}
	defer proxyListener.Close() // nolint:errcheck
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
		defer cancel()
		if srv.Shutdown(waitCtx) != nil {
			srv.Close() //nolint:errcheck,gosec
		}
	})
	err = srv.Serve(proxyListener)
	if !stop() {
		<-closed
		return nil
	}
	return err
}

// optionalProxyHeader restores go-proxyproto's pre-v0.15 lenient default (USE):
// honor a PROXY header when an upstream proxy sends one, but ALSO accept
// connections that arrive without one (direct dmsg clients doing a Noise
// handshake, health checks). v0.15 changed the zero-value default to REQUIRE,
// which rejects every header-less connection with ErrNoProxyProtocol — that
// silently broke the client-facing dmsg listener fleet-wide.
func optionalProxyHeader(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
	return proxyproto.USE, nil
}
