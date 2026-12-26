// Package visor pkg/visor/peer_sessions.go c3-vis-core
package visor

import (
	"context"
	"net"
	"net/http"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

// peerSessionsEnd closes the terminals, file transfers and remote control pk
// has open. A command it already started may run on.
func (v *Visor) peerSessionsEnd(pk cipher.PubKey) {
	if n := v.peerSessions.End(pk); n > 0 && v.log != nil {
		v.log.WithField("pk", pk.String()).WithField("sessions", n).Info("Ending what a removed or limited key had open")
	}
	if v.dmsgPty != nil {
		v.dmsgPty.ShellsEnd(pk)
	}
}

// peerSessionConn leaves the record of open sessions when it closes.
type peerSessionConn struct {
	net.Conn
	forget func()
	once   sync.Once
}

func (c *peerSessionConn) Close() error {
	c.once.Do(c.forget)
	return c.Conn.Close()
}

// peerSessionHandler records every request to next, so that a web terminal
// ends with its key.
func (v *Visor) peerSessionHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var pk cipher.PubKey
		host, _, err := net.SplitHostPort(req.RemoteAddr)
		if err != nil || pk.Set(host) != nil {
			next.ServeHTTP(w, req)
			return
		}
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		defer v.peerSessions.Add(pk, cancel)()
		if ok, err := v.unlimitedOnly(v.ptyWhitelist).Get(pk); err != nil || !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}
