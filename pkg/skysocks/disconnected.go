// Package skysocks pkg/skysocks/disconnected.go c4-app-proxy
//
// Loopback listener that holds :1080 while there is no exit, serving status pages and the
// interstitial. No real traffic is tunneled.
package skysocks

import (
	"context"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/proxyinterstitial"
	"github.com/skycoin/skywire/pkg/proxystatus"
)

// ServeDisconnected serves lis locally until ctx is canceled or lis fails, then closes lis
// to free the port for the live client. The caller owns lis.
func ServeDisconnected(ctx context.Context, lis net.Listener, appCl *app.Client, resolvers *LocalResolvers) {
	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck,gosec
	}()
	for {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		go disconnectedConn(conn, appCl, resolvers)
	}
}

// ServeDisconnectedWait serves addr for d or until ctx ends, covering the reconnect sleep.
// A bind failure still waits, to avoid a dial hot loop.
func ServeDisconnectedWait(ctx context.Context, addr string, appCl *app.Client, d time.Duration, resolvers *LocalResolvers) {
	wctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	lis, err := ReuseListen(addr)
	if err == nil {
		ServeDisconnected(wctx, lis, appCl, resolvers)
	}
	<-wctx.Done()
}

// disconnectedConn answers a connection with no exit, serving status pages, mesh names via
// resolvers, else the interstitial (plaintext HTTP) or declining.
func disconnectedConn(conn net.Conn, appCl *app.Client, resolvers *LocalResolvers) {
	defer conn.Close() //nolint:errcheck,gosec
	override := func(host string) []byte {
		if surface, ok := proxystatus.Match(host); ok && surface == proxystatus.SurfaceSkysocks {
			return statusHTTPResponse(proxystatus.Render(disconnectedSnapshot(appCl)))
		}
		return nil
	}

	if resolvers == nil {
		_ = proxyinterstitial.ServeSOCKS5(conn, "not connected to the exit yet", "skysocks", override, nil) //nolint:errcheck
		return
	}

	// forceNoAuth: there is no exit to defer an auth negotiation to, which is
	// what ServeSOCKS5 assumes on this path too.
	br, ok := readBrowserRequest(conn, true)
	if !ok {
		return
	}
	if port, found := resolvers.PortFor(br.host); found {
		rc, err := resolvers.Open(port, br.greeting, br.req)
		if err == nil {
			defer rc.Close() //nolint:errcheck,gosec
			clearDeadlines(conn, rc)
			Splice(conn, rc)
			return
		}
		if appCl != nil {
			appCl.Log().Debugf("local resolver on port %d did not answer for %s: %v", port, br.host, err)
		}
	}
	_ = proxyinterstitial.ServeSOCKS5Parsed(conn, br.host, br.port, //nolint:errcheck
		"not connected to the exit yet", "skysocks", override, nil)
}

// disconnectedSnapshot returns the app-RPC status base with a "no active session to the
// exit" note.
func disconnectedSnapshot(appCl *app.Client) proxystatus.Snapshot {
	snap := baseStatusSnapshot(appCl)
	snap.Running = false
	snap.Note = "no active session to the exit"
	return snap
}
