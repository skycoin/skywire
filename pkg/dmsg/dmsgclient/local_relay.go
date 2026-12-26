// Package dmsgclient pkg/dmsg/dmsgclient/local_relay.go c1-net-dmsg
//
// Bootstraps a standalone dmsg client that attaches to a local visor instead of dialing
// servers. The tool keeps its fixed key, which others know, and only the transport moves.
package dmsgclient

import (
	"context"
	"fmt"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// LocalRelayIdentity reads the acceptor's hello and hangs up, returning the visor's key and
// relay port. It creates no dmsg client, so no throwaway key is made.
func LocalRelayIdentity(ctx context.Context, network, addr string) (cipher.PubKey, uint16, error) {
	return dmsg.LocalRelayDialer{Network: network, Addr: addr}.PubKey(ctx)
}

// StartDmsgLocalRelay serves a RelayOnly, NoRegister dmsg client on the local visor's relay
// and blocks until it holds the session or ctx ends. Its empty discovery is deliberate.
func StartDmsgLocalRelay(ctx context.Context, dlog *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, network, addr string) (*dmsg.Client, func(), cipher.PubKey, error) {
	if dlog == nil {
		return nil, nil, cipher.PubKey{}, fmt.Errorf("nil logger")
	}
	dmsgC := dmsg.NewClient(pk, sk, direct.NewClient(nil, dlog), &dmsg.Config{
		MinSessions: 1,
		RelayOnly:   true,
		NoRegister:  true,
		ClientType:  "attached",
	})
	dmsgC.SetLogger(dlog)

	relayPK, err := dmsgC.AttachLocalRelay(ctx, network, addr)
	if err != nil {
		_ = dmsgC.Close() //nolint:errcheck
		return nil, nil, cipher.PubKey{}, fmt.Errorf("dmsg local relay attach: %w", err)
	}

	go dmsgC.Serve(ctx)

	stop := func() {
		if err := dmsgC.Close(); err != nil {
			dlog.WithError(err).Debug("Disconnected from the local dmsg relay.")
		}
	}
	dlog.WithField("relay", relayPK.String()).WithField("addr", network+"://"+addr).
		Debug("Attaching to the local dmsg relay...")
	select {
	case <-ctx.Done():
		stop()
		return nil, nil, cipher.PubKey{}, ctx.Err()
	case <-dmsgC.Ready():
		dlog.WithField("relay", relayPK.String()).Debug("Attached to the local dmsg relay.")
		return dmsgC, stop, relayPK, nil
	}
}
