// Package visor pkg/visor/dual_listen.go c3-vis-core
// Binds dmsg ports on skynet too. The networker may register late, so mirrors wait for it,
// and they must use remotePK() for peer PKs.
package visor

import (
	"context"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// skynetMirrorInitialBackoff is the first wait for the networker, doubling up to
// skynetMirrorMaxBackoff.
const (
	skynetMirrorInitialBackoff = 200 * time.Millisecond
	skynetMirrorMaxBackoff     = 5 * time.Second
)

// goServeSkynetMirror waits for the skynet networker, listens on port and runs the blocking
// serve. label is a short log tag.
func goServeSkynetMirror(
	ctx context.Context,
	pk cipher.PubKey,
	port uint16,
	label string,
	log logging.FieldLogger,
	serve func(net.Listener),
) {
	go func() {
		if !waitForSkynetNetworker(ctx) {
			return
		}
		addr := appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: pk,
			Port:   routing.Port(port),
		}
		lis, err := appnet.ListenContext(ctx, addr)
		if err != nil {
			log.WithError(err).
				WithField("port", port).
				WithField("label", label).
				Warn("Skynet mirror listen failed; service available on dmsg only")
			return
		}
		log.WithField("port", port).
			WithField("label", label).
			Debug("Skynet mirror listener bound (dmsg + skynet parity)")
		serve(lis)
	}()
}

// waitForSkynetNetworker polls with backoff, returning false if ctx is canceled first.
func waitForSkynetNetworker(ctx context.Context) bool {
	backoff := skynetMirrorInitialBackoff
	for {
		if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
			if backoff < skynetMirrorMaxBackoff {
				backoff *= 2
				if backoff > skynetMirrorMaxBackoff {
					backoff = skynetMirrorMaxBackoff
				}
			}
		}
	}
}

// remotePK returns the peer PK from a dmsg or skynet address. Use it instead of casting to
// dmsg.Addr.
func remotePK(addr net.Addr) (cipher.PubKey, bool) {
	switch a := addr.(type) {
	case dmsg.Addr:
		return a.PK, true
	case appnet.Addr:
		return a.PubKey, true
	case routing.Addr:
		// A route-group conn reports its remote as the route descriptor's source address.
		return a.PubKey, true
	}
	return cipher.PubKey{}, false
}
