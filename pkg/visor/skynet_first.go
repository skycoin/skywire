// Package visor pkg/visor/skynet_first.go c3-vis-core
package visor

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skynet"
)

// streamDialerFunc adapts a dial function to pty.StreamDialer.
type streamDialerFunc func(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error)

func (f streamDialerFunc) DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	return f(ctx, pk, port)
}

// dialSkynetFirst dials pk:port with skynetDial and, when that fails or takes
// longer than skynet.DefaultSkynetWait, with dmsgDial. It returns the conn
// and the network that carries it, skynet or dmsg.
func dialSkynetFirst(ctx context.Context, service string, pk cipher.PubKey, port uint16, skynetDial, dmsgDial streamDialerFunc) (net.Conn, string, error) {
	first := skynetWaitDialer{dialer: skynetDial, wait: skynet.DefaultSkynetWait, service: service}
	conn, err := first.DialStream(ctx, pk, port)
	if err == nil {
		return conn, skynet.TransportSkynet, nil
	}
	conn, dmsgErr := dmsgDial(ctx, pk, port)
	if dmsgErr != nil {
		return nil, "", fmt.Errorf("skynet: %v; dmsg: %w", err, dmsgErr)
	}
	return conn, skynet.TransportDmsg, nil
}
