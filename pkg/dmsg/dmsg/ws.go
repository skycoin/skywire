//go:build !(tinygo && js && wasm)

// Package dmsg pkg/dmsg/dmsg/ws.go c1-net-dmsg
//
// dmsg over WebSocket reuses Noise+yamux on coder/websocket's net.Conn. Browsers can only
// use this, as they lack raw sockets.
package dmsg

import (
	"context"
	"fmt"

	"github.com/0magnet/yamux"
	"github.com/coder/websocket"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// dialSessionWS dials Server.AddressWS and returns a ready yamux+Noise session. js/wasm
// always uses it.
func (ce *Client) dialSessionWS(ctx context.Context, entry *disc.Entry) (ClientSession, error) {
	if insecureWSBlocked(entry.Server.AddressWS) {
		return ClientSession{}, fmt.Errorf("ws: refusing insecure %q from an https page (browser blocks mixed content) — use a wss:// dmsg server", entry.Server.AddressWS)
	}
	c, _, err := websocket.Dial(ctx, entry.Server.AddressWS, nil)
	if err != nil {
		return ClientSession{}, fmt.Errorf("ws: dial %q: %w", entry.Server.AddressWS, err)
	}
	conn := websocket.NetConn(context.Background(), c, websocket.MessageBinary)

	dSes, err := makeClientSession(&ce.EntityCommon, ce.porter, conn, entry.Static)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	dSes.sm.yamux, err = yamux.Client(conn, YamuxConfig())
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	ce.log.Infof("ws stream session initial for %s", dSes.RemotePK().String())
	return dSes, nil
}
