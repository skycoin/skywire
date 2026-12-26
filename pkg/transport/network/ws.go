// Package network pkg/transport/network/ws.go c2-net-transport
//
// WS is a direct visor-to-visor WebSocket transport, distinct from the dmsg WebSocket
// carrier. Browsers can dial it but not accept it.
package network

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/stcp"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// wsClient is the WS-transport implementation of Client. table maps a peer PK to
// its wss:// (or ws://) URL.
type wsClient struct {
	// dmsgWS holds the dmsg-over-WebSocket http.Handler, loosely typed to keep net/http out of
	// TinyGo. Only ws_native.go loads it.
	dmsgWS *atomic.Value
	*genericClient
	table stcp.PKTable
	// sharedListener, if set, is the unified port's HTTP virtual listener for the WS server,
	// untagged as net.Listener.
	sharedListener net.Listener
	// ar is the addrresolver.APIClient, `any` for TinyGo. Native uses it to dial peers not in the
	// table via their stcpr address. Nil in browsers.
	ar any
	// wsLis is the running *wsListener (native only), so ServeHTTP can pass it handshakes from a
	// foreign HTTP server.
	wsLis any
}

func newWS(generic *genericClient, table stcp.PKTable) Client {
	client := &wsClient{genericClient: generic, table: table}
	client.netType = types.WS
	return client
}

// ErrWSEntryNotFound is returned when the requested PK has no WS URL in the table.
var ErrWSEntryNotFound = errors.New("ws: entry not found in PK table")

// Dial implements Client. It resolves the peer's WS URL, dials it and wraps the conn in a
// skywire transport.
func (c *wsClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}

	// Resolve from the table first, then AR. Guard the table, which is nil on native visors and
	// would panic.
	var url string
	var ok bool
	if c.table != nil {
		url, ok = c.table.Addr(rPK)
	}
	if !ok {
		url, ok = c.resolveWSURLViaAR(ctx, rPK)
	}
	if !ok {
		return nil, ErrWSEntryNotFound
	}
	c.log.Debugf("Dialing WS %v @ %s", rPK, url)
	c.announceDial(types.WS, url)

	conn, err := wsDial(ctx, url)
	if err != nil {
		return nil, err
	}

	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}
