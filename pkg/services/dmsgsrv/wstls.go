// Package dmsgsrv pkg/services/dmsgsrv/wstls.go c3-vis-appsvc
//
// Built-in wss, where a dmsg server terminates TLS for its own <DNSLabel>.<suffix> host via
// Let's Encrypt. Shared by the standalone service and a visor's folded-in server.
package dmsgsrv

import (
	"crypto/tls"
	"net"

	"golang.org/x/crypto/acme/autocert"

	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// ServeWSTLS adds a wss listener on addr, which needs :443 for TLS-ALPN-01. A bind failure
// returns nil and does not fail startup. The caller closes the returned listener.
func ServeWSTLS(log *logging.Logger, srv *dmsg.Server, addr, cacheDir, wssHost, advertisedWSURL string, aliasHosts ...string) net.Listener {
	if addr == "" || wssHost == "" || cacheDir == "" {
		return nil
	}
	acm := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(append([]string{wssHost}, aliasHosts...)...),
		Cache:      autocert.DirCache(cacheDir),
	}
	tlsLis, err := tls.Listen("tcp", addr, acm.TLSConfig())
	if err != nil {
		log.WithError(err).Warnf("dmsg-ws-tls: cannot bind %s (a reverse proxy or another dmsg server may own it) — leaving TLS to an external front", addr)
		return nil
	}
	log.WithField("ws_url", advertisedWSURL).WithField("tls_addr", addr).WithField("cache", cacheDir).
		Infof("dmsg-ws-tls: self-terminating wss for %s via Let's Encrypt — no reverse proxy needed", wssHost)
	go func() {
		if serr := srv.ServeWS(tlsLis, advertisedWSURL); serr != nil {
			log.Errorf("dmsg-ws-tls ServeWS: %v", serr)
		}
	}()
	return tlsLis
}
