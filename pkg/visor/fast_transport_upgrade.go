// Package visor pkg/visor/fast_transport_upgrade.go c3-vis-core
package visor

import (
	"context"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// fastTransportUpgradeEvery is how long a peer is left alone after a try.
const fastTransportUpgradeEvery = 10 * time.Minute

// fastTransportUpgradeTypes were up to 7 times as fast as sudph between two home devices.
var fastTransportUpgradeTypes = []tptypes.Type{tptypes.STCPR, tptypes.QUIC}

// fastTransportUpgrades holds when each peer was last tried.
type fastTransportUpgrades struct {
	mu    sync.Mutex
	tried map[cipher.PubKey]time.Time
}

// due reports whether pk may be tried now, and counts that as a try.
func (u *fastTransportUpgrades) due(pk cipher.PubKey) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	for peer, at := range u.tried {
		if now.Sub(at) >= fastTransportUpgradeEvery {
			delete(u.tried, peer)
		}
	}
	if _, waits := u.tried[pk]; waits {
		return false
	}
	if u.tried == nil {
		u.tried = make(map[cipher.PubKey]time.Time)
	}
	u.tried[pk] = now
	return true
}

// fastTransportUpgradeable reports whether all direct transports among present are punched
// through a NAT, so that a plain connection can still be faster.
func fastTransportUpgradeable(present []tptypes.Type) bool {
	for _, t := range present {
		if t != tptypes.SUDPH && t != tptypes.WEBRTC {
			return false
		}
	}
	return len(present) > 0
}

// fastTransportUpgraded reports a direct transport to pk that needs no upgrade.
func fastTransportUpgraded(tpM *transport.Manager, pk cipher.PubKey) bool {
	present := fastTransportsTo(tpM, pk)
	return len(present) > 0 && !fastTransportUpgradeable(present)
}

// fastTransportUpgrade tries stcpr and squicr in the background when the peer has only sudph
// or WebRTC. VStreamMux takes the better one for the next dial.
func (v *Visor) fastTransportUpgrade(ctx context.Context, remotePK cipher.PubKey) {
	if !fastTransportUpgradeable(fastTransportsTo(v.tpM, remotePK)) {
		return
	}
	var types []tptypes.Type
	for _, t := range fastTransportUpgradeTypes {
		if v.tpM.KnownNetwork(t) {
			types = append(types, t)
		}
	}
	if len(types) == 0 || !v.fastTransportUpgrades.due(remotePK) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fastTransportRaceTimeout)
		defer cancel()
		err := v.tpM.AddLocalTransport(ctx, remotePK)
		if err != nil {
			err = v.fastTransportRun(ctx, remotePK, types, nil, fastTransportUpgraded)
		}
		log := v.log.WithField("remote_pk", remotePK.String())
		if err != nil {
			log.WithError(err).Debug("No faster transport than sudph or WebRTC.")
			return
		}
		log.Info("Added a faster transport beside sudph or WebRTC.")
	}()
}
