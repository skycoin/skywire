// Package router pkg/router/leg_ack_wait.go c2-net-routing
package router

import (
	"time"

	"github.com/skycoin/skywire/pkg/routing"
)

// legAckLateWindow is how long an ack that missed its timeout is still acted
// on. The peer moves the chain before it acks, so a late ack is a done move.
const legAckLateWindow = time.Minute

// legAckWait is the registration of one re-home, split or adopt request that
// waits for the peer's ack.
type legAckWait struct {
	nonce uint64
	acks  chan byte
}

func legAckExpect(nonce uint64) *legAckWait {
	w := &legAckWait{nonce: nonce, acks: make(chan byte, 1)}
	rehomeWaiters.Store(nonce, w.acks)
	return w
}

func (w *legAckWait) cancel() { rehomeWaiters.Delete(w.nonce) }

// await returns the ack's flags, or false after leg.rehome_ack_timeout. late
// then runs if a positive ack still arrives within legAckLateWindow.
func (w *legAckWait) await(late func()) (byte, bool) {
	select {
	case flags := <-w.acks:
		w.cancel()
		return flags, true
	case <-time.After(legRehomeAckTimeout()):
	}
	go func() {
		defer w.cancel()
		select {
		case flags := <-w.acks:
			if legAckPositive(flags) {
				late()
			}
		case <-time.After(legAckLateWindow):
		}
	}()
	return 0, false
}

func legAckPositive(flags byte) bool {
	return flags&routing.LegRehomeAck != 0 && flags&routing.LegRehomeRefused == 0
}
