// Package dmsg pkg/dmsg/dmsg/peer_miss.go c1-net-dmsg
package dmsg

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A destination that no peer holds is refused for a while without asking the peers
// again. The pause starts short, as the client may just be connecting, and doubles.
const (
	peerMissPauseMin = time.Second
	peerMissPauseMax = 30 * time.Second
)

// peerMissCap bounds the cache. When it is full of live entries, new misses are
// not recorded.
const peerMissCap = 8192

// peerMissRecord is the pause that one destination is in, or was in last.
type peerMissRecord struct {
	until time.Time
	pause time.Duration
}

// lapsed reports whether the misses are too old to lengthen the next pause.
func (r peerMissRecord) lapsed(now time.Time) bool {
	return now.After(r.until.Add(peerMissPauseMax))
}

// peerMissed reports whether every peer recently reported dst absent.
func (c *EntityCommon) peerMissed(dst cipher.PubKey) bool {
	c.peerMissMx.Lock()
	defer c.peerMissMx.Unlock()
	return time.Now().Before(c.peerMiss[dst].until)
}

// notePeerMiss records that every peer asked for dst reported it absent.
func (c *EntityCommon) notePeerMiss(dst cipher.PubKey) {
	now := time.Now()
	c.peerMissMx.Lock()
	defer c.peerMissMx.Unlock()
	if c.peerMiss == nil {
		c.peerMiss = make(map[cipher.PubKey]peerMissRecord)
	}
	last, ok := c.peerMiss[dst]
	if !ok && len(c.peerMiss) >= peerMissCap {
		for pk, record := range c.peerMiss {
			if record.lapsed(now) {
				delete(c.peerMiss, pk)
			}
		}
		if len(c.peerMiss) >= peerMissCap {
			return
		}
	}
	pause := peerMissPauseMin
	if ok && !last.lapsed(now) {
		pause = min(2*last.pause, peerMissPauseMax)
	}
	c.peerMiss[dst] = peerMissRecord{until: now.Add(pause), pause: pause}
}

// clearPeerMiss forgets dst after a peer carried a request to it.
func (c *EntityCommon) clearPeerMiss(dst cipher.PubKey) {
	c.peerMissMx.Lock()
	delete(c.peerMiss, dst)
	c.peerMissMx.Unlock()
}
