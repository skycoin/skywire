// Package appnet pkg/app/appnet/dial_fallback.go c2-vis-appsvc
package appnet

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// ConnDialer dials one appnet Addr. It abstracts the dial primitive so that all callers
// share the ordered-try logic.
type ConnDialer func(ctx context.Context, addr Addr) (net.Conn, error)

// DialWithFallback tries pk:port over each network in nets in order, not raced, and
// returns the first conn and its network. If all fail it returns the last error.
func DialWithFallback(ctx context.Context, dial ConnDialer, pk cipher.PubKey, port routing.Port, nets ...Type) (net.Conn, Type, error) {
	var lastErr error
	for _, n := range nets {
		if n == "" {
			continue
		}
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		default:
		}
		conn, err := dial(ctx, Addr{Net: n, PubKey: pk, Port: port})
		if err == nil {
			return conn, n, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, "", fmt.Errorf("appnet: no network to dial %s:%d", pk, port)
	}
	return nil, "", fmt.Errorf("appnet: all networks failed to dial %s:%d: %w", pk, port, lastErr)
}

// OtherNet returns the other of skynet and dmsg, or "" for any other value.
func OtherNet(n Type) Type {
	switch n {
	case TypeSkynet:
		return TypeDmsg
	case TypeDmsg:
		return TypeSkynet
	default:
		return ""
	}
}
