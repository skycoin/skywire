// Package logserver pkg/visor/logserver/access.go c3-vis-core
package logserver

import (
	"context"
	"net"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/accesslog"
)

// sitesPort is the port the vhosts and the website are served on.
const sitesPort = 80

// SetAccessLog sets where visits to the vhosts and the website are written.
// The visor's own pages on its bare name, such as /health, are not.
func (api *API) SetAccessLog(l *accesslog.Log) { api.accessLog = l }

type transportNameKey struct{}

// WithTransportName marks a request context with what carried the request:
// dmsg, skynet, or self for the visor's own proxy.
func WithTransportName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, transportNameKey{}, name)
}

// siteVisit is req as a visit to vhost, or to the website when that is empty.
func siteVisit(req *http.Request, vhost string) accesslog.Visit {
	var pk cipher.PubKey
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	known := err == nil && pk.Set(host) == nil
	transport, _ := req.Context().Value(transportNameKey{}).(string) //nolint:errcheck
	v := accesslog.Visit{Port: sitesPort, Vhost: vhost, Peer: accesslog.PeerName(pk, known), Transport: transport}
	if vhost == "" || vhost == AnyVhost {
		v.Host = vhostName(req.Host)
	}
	return v
}
