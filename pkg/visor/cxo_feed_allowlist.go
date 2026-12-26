// Package visor pkg/visor/cxo_feed_allowlist.go c3-vis-core
// Gates service-consumed CXO feeds to the peer whitelist plus the consuming service's PK. A
// feed with neither is left open.
package visor

import (
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// gatedCXOFeed pairs a publisher with its consuming service PK, so its allowlist can be
// recomputed.
type gatedCXOFeed struct {
	pub         *treestore.Publisher
	consumer    cipher.PubKey
	consumerSet bool
}

// composeFeedAllowlist returns the peer whitelist plus consumer, or nil (open) if empty, so
// no feed locks everyone out.
func composeFeedAllowlist(v *Visor, consumer cipher.PubKey, consumerSet bool) []cipher.PubKey {
	seen := make(map[cipher.PubKey]struct{})
	var out []cipher.PubKey
	add := func(pk cipher.PubKey) {
		if pk == (cipher.PubKey{}) {
			return
		}
		if _, dup := seen[pk]; dup {
			return
		}
		seen[pk] = struct{}{}
		out = append(out, pk)
	}

	if v.peerWhitelist != nil {
		if all, err := v.peerWhitelist.All(); err == nil {
			for pk := range all {
				add(pk)
			}
		}
	}
	if consumerSet {
		add(consumer)
	}

	if len(out) == 0 {
		// Both the peer whitelist is empty and the consumer is unknown:
		// leave the feed OPEN rather than gate to an empty set.
		return nil
	}
	return out
}

// registerGatedCXOFeed records a publisher for later allowlist refreshes, ignoring nil ones.
func (v *Visor) registerGatedCXOFeed(pub *treestore.Publisher, consumer cipher.PubKey, consumerSet bool) {
	if pub == nil {
		return
	}
	v.gatedCXOFeedsMu.Lock()
	v.gatedCXOFeeds = append(v.gatedCXOFeeds, gatedCXOFeed{
		pub:         pub,
		consumer:    consumer,
		consumerSet: consumerSet,
	})
	v.gatedCXOFeedsMu.Unlock()
}

// refreshGatedCXOAllowlists reapplies every feed's allowlist after the peer whitelist
// changes.
func (v *Visor) refreshGatedCXOAllowlists() {
	v.gatedCXOFeedsMu.Lock()
	feeds := make([]gatedCXOFeed, len(v.gatedCXOFeeds))
	copy(feeds, v.gatedCXOFeeds)
	v.gatedCXOFeedsMu.Unlock()

	for _, fd := range feeds {
		fd.pub.SetAllowlist(composeFeedAllowlist(v, fd.consumer, fd.consumerSet))
	}
}
