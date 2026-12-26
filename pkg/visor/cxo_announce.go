// Package visor pkg/visor/cxo_announce.go c3-vis-core
// The announce loop and keepalive check shared by the registration feeds (dmsg discovery, SD
// and AR).
package visor

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
)

// cxoAnnounceInterval is short enough to re-link within cxoKeepaliveHealthyWindow.
const cxoAnnounceInterval = 30 * time.Second

// cxoKeepaliveHealthyWindow is about 3 announce intervals, so one miss does not flap the
// HTTP fallback.
const cxoKeepaliveHealthyWindow = 95 * time.Second

// cxoKeepaliveHealthy reports whether HTTP re-registration can be skipped. A new subscribed
// conn forces one, since the service may have lost its store.
func cxoKeepaliveHealthy(pub *treestore.Publisher, peer cipher.PubKey, lastOK *atomic.Int64, log *logging.Logger) func() (bool, uint64) {
	var (
		mu    sync.Mutex
		conn  *node.Conn
		epoch uint64
	)
	return func() (bool, uint64) {
		mu.Lock()
		defer mu.Unlock()
		last := lastOK.Load()
		if last == 0 || time.Since(time.Unix(0, last)) >= cxoKeepaliveHealthyWindow {
			return false, epoch
		}
		subs := pub.Subscriptions(peer)
		if len(subs) == 0 {
			return false, epoch
		}
		// Stay on the current conn while subscribed, since a peer can hold two in no order.
		if slices.Contains(subs, conn) {
			return true, epoch
		}
		conn = subs[0]
		epoch++
		log.WithField("peer", peer).WithField("epoch", epoch).WithField("conns", len(subs)).
			Debug("CXO keepalive: subscription on a new conn; next registration goes over HTTP")
		return true, epoch
	}
}

// announceFeed announces pub to peer until ctx ends, stamping lastOK on success. AnnounceTo
// is idempotent.
func announceFeed(ctx context.Context, pub *treestore.Publisher, peer cipher.PubKey, lastOK *atomic.Int64, label string, log *logging.Logger) {
	t := time.NewTicker(cxoAnnounceInterval)
	defer t.Stop()
	announce := func() {
		dctx, cancel := context.WithTimeout(ctx, cxoAnnounceInterval/2)
		defer cancel()
		if err := pub.AnnounceTo(dctx, peer); err != nil {
			log.WithError(err).WithField("peer", peer).Tracef("%s: announce failed", label)
			return
		}
		lastOK.Store(time.Now().UnixNano())
	}
	announce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			announce()
		}
	}
}
