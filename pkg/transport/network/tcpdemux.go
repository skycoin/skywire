// Package network pkg/transport/network/tcpdemux.go c2-net-transport
//
// tcpDemux shares one TCP listener among WS, stcpr and optionally dmsg using cmux. An
// unconsumed cmux listener would stall its connections.
package network

import (
	"io"
	"net"

	"github.com/soheilhy/cmux"

	"github.com/skycoin/skywire/pkg/transport/network/handshake"
)

// tcpDemux fans one TCP listener out to WS, stcpr and dmsg virtual listeners. Closing it
// closes the master listener and them.
type tcpDemux struct {
	master net.Listener
	ws     net.Listener
	stcpr  net.Listener
	dmsg   net.Listener // nil unless the in-process dmsg server shares this port
}

func newTCPDemux(master net.Listener, withDMSG bool) *tcpDemux {
	m := cmux.New(master)
	// The peer speaks first in all protocols here. One that does not would keep
	// its connection for good.
	m.SetReadTimeout(handshake.Timeout)
	// Order matters: match the HTTP/1 (WebSocket-upgrade) connections first.
	ws := m.Match(cmux.HTTP1Fast())
	d := &tcpDemux{master: master, ws: ws}
	if !withDMSG {
		// Nothing else consumes this port: everything non-HTTP is the raw
		// skywire stcpr handshake, exactly as before the dmsg branch existed.
		d.stcpr = m.Match(cmux.Any())
		go m.Serve() //nolint:errcheck // returns when the master listener closes
		return d
	}
	// With dmsg sharing the port, match stcpr by its handshake.Message and leave the catch-all to
	// dmsg, which has no fixed prefix.
	d.stcpr = m.Match(matchSTCPRHello)
	d.dmsg = m.Match(cmux.Any())
	go m.Serve() //nolint:errcheck // returns when the master listener closes
	return d
}

// WS returns the virtual listener carrying HTTP/1 (WebSocket-upgrade) connections.
func (d *tcpDemux) WS() net.Listener { return d.ws }

// STCPR returns the virtual listener carrying the raw skywire handshake.
func (d *tcpDemux) STCPR() net.Listener { return d.stcpr }

// DMSG returns the virtual listener carrying dmsg sessions, or nil when the
// demux was built without that branch.
func (d *tcpDemux) DMSG() net.Listener { return d.dmsg }

// Close closes the master listener, stopping cmux and the virtual listeners.
func (d *tcpDemux) Close() error { return d.master.Close() }

// matchSTCPRHello reads exactly the handshake message. cmux.PrefixMatcher wants one more
// byte, which never comes, and every stcpr handshake fails.
func matchSTCPRHello(r io.Reader) bool {
	buf := make([]byte, len(handshake.Message))
	if _, err := io.ReadFull(r, buf); err != nil {
		return false
	}
	return string(buf) == handshake.Message
}
