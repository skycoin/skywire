// Package network pkg/transport/network/ws_resolve.go c2-net-transport
//
// Finding a peer's WebSocket address through the address resolver.
package network

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// resolveWSURLViaAR returns ws://host:port/ from the peer's stcpr AR record, as WS shares
// that port. ok is false without a client or record.
func (c *wsClient) resolveWSURLViaAR(ctx context.Context, rPK cipher.PubKey) (string, bool) {
	ar, _ := c.ar.(addrresolver.APIClient)
	if ar == nil {
		return "", false
	}
	vd, err := ar.Resolve(ctx, string(types.STCPR), rPK)
	if err != nil {
		return "", false
	}
	// The port may be separate in VisorData.Port, and omitting it would dial 80 or 443.
	addr := canonicalAddr(vd.RemoteAddr, vd.Port)
	if addr == "" {
		return "", false
	}
	return "ws://" + addr + "/", true
}
