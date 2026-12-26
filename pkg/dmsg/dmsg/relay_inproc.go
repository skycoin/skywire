// Package dmsg pkg/dmsg/dmsg/relay_inproc.go c1-net-dmsg
//
// In-process attach over an in-memory pipe, for a hosted service with its own key. The guest
// is NoRegister, unlike the churning clients of #4500/#4501.
package dmsg

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
)

// InProcessRelayDialer attaches the caller to host's relay over net.Pipe. It refuses other
// carriers and addresses so a misconfigured guest fails loudly.
func (ce *Client) InProcessRelayDialer(ctx context.Context, allow func(cipher.PubKey) bool) SessionDialer {
	return func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		if network != CarrierSkynet {
			return nil, fmt.Errorf("dmsg in-process relay: unsupported carrier %q", network)
		}
		pk, _, err := ParseSkynetAddr(addr)
		if err != nil {
			return nil, err
		}
		if pk != ce.pk {
			return nil, fmt.Errorf("dmsg in-process relay: address names %s, host is %s", pk, ce.pk)
		}
		hostEnd, guestEnd := net.Pipe()
		go func() {
			// Use the host's ctx, since dialCtx ends after the handshake and would tear the session
			// down.
			if err := ce.AcceptLocalRelaySession(ctx, hostEnd, allow); err != nil {
				ce.log.WithError(err).Debug("dmsg in-process relay session ended with error")
			}
			_ = hostEnd.Close() //nolint:errcheck
		}()
		return guestEnd, nil
	}
}

// AttachInProcess gives guest one session to host over an in-memory pipe. It errors if both
// share a key, which would evict each other.
func AttachInProcess(ctx context.Context, host, guest *Client, port uint16, allow func(cipher.PubKey) bool) error {
	if host == nil || guest == nil {
		return fmt.Errorf("dmsg in-process relay: nil client")
	}
	if host.pk == guest.pk {
		return fmt.Errorf("dmsg in-process relay: guest shares the host's key %s", host.pk)
	}
	guest.SetSessionDialer(host.InProcessRelayDialer(ctx, allow))
	if !guest.SetRelayPeers([]cipher.PubKey{host.pk}, port) {
		return fmt.Errorf("dmsg in-process relay: host %s was not accepted as a relay peer", host.pk)
	}
	return nil
}
