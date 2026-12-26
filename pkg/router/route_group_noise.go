// Package router pkg/router/route_group_noise.go c2-net-routing
package router

import (
	"context"
	"fmt"

	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/routing"
)

// perFrameNoiseCap returns CapPerFrameNoise if we want it and this handshake is encrypted,
// else 0. It takes encrypt since rg.encrypt is unset on the initiator's first send.
func (rg *RouteGroup) perFrameNoiseCap(encrypt bool) uint16 {
	if rg.perFrameNoiseWant && encrypt {
		return routing.CapPerFrameNoise
	}
	return 0
}

// nextPerFrameNoiseMsg returns the KK message for this handshake, cached so retransmits do
// not advance the noise state. Called with rg.mu held.
func (rg *RouteGroup) nextPerFrameNoiseMsg() ([]byte, error) {
	if rg.perFrameNoiseMsg != nil {
		return rg.perFrameNoiseMsg, nil
	}
	if rg.ns == nil {
		// A responder must read msg1 before writing msg2, which handlePacket does, so return none
		// rather than write out of turn and have noise reject it.
		if !rg.nsConf.Initiator {
			return nil, nil
		}
		ns, err := noise.New(noise.HandshakeKK, rg.nsConf)
		if err != nil {
			return nil, err
		}
		rg.ns = ns
	}
	// Write only on our turn in the noise pattern. Resends use the cache above.
	if !rg.ns.WriterTurn() {
		return nil, nil
	}
	msg, err := rg.ns.MakeHandshakeMessage()
	if err != nil {
		return nil, err
	}
	rg.perFrameNoiseMsg = msg
	if rg.ns.HandshakeFinished() {
		rg.wirePerFrameNoise()
	}
	return msg, nil
}

// wirePerFrameNoise installs seal/open on the mux once, using the frame sequence as the
// AEAD nonce. They are stateless, so per-leg concurrency is safe. Called holding rg.mu.
func (rg *RouteGroup) wirePerFrameNoise() {
	rg.perFrameNoiseOnce.Do(func() {
		ns := rg.ns
		if ns == nil || rg.mux == nil {
			return
		}
		rg.mux.seal = func(seq uint32, plaintext []byte) []byte {
			return ns.SealWithNonce(uint64(seq), plaintext)
		}
		rg.mux.open = func(seq uint32, ciphertext []byte) ([]byte, error) {
			return ns.OpenWithNonce(uint64(seq), ciphertext)
		}
		rg.perFrameNoiseActive = true
		rg.logger.Debug("Per-frame noise active: mux seal/open wired, EncryptConn bypassed")
	})
}

func (rg *RouteGroup) sendHandshake(encrypt bool) error {
	rg.mu.Lock()
	defer rg.mu.Unlock()

	if len(rg.legs) == 0 || rg.legs[0].fwd == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), closeRoutineTimeout)
	defer cancel()

	for i := 0; i < len(rg.legs); i++ {
		tp := rg.legs[i].tp

		if tp == nil {
			continue
		}

		rule := rg.legs[i].fwd
		// CapFEC is advertised only if Config.MuxFEC (routing.mux_fec) opts in, since repair frames
		// add 25%+ overhead. It activates only if the peer advertises it too.
		caps := muxHandshakeCaps() | routing.CapLegState | routing.CapUniDir | routing.CapLegRehome
		if DeliveryCRCAdvertised() {
			caps |= routing.CapDeliveryCRC
		}
		if rg.cfg != nil && rg.cfg.FEC {
			caps |= routing.CapFEC
		}
		var packet routing.Packet
		if pfn := rg.perFrameNoiseCap(encrypt); pfn != 0 {
			msg, mErr := rg.nextPerFrameNoiseMsg()
			if mErr != nil {
				// Never fall back to plaintext. Abort rather than advertise a capability we cannot honor.
				return fmt.Errorf("per-frame noise handshake message: %w", mErr)
			}
			if msg != nil {
				packet = routing.MakeHandshakePacketWithNoise(rule.NextRouteID(), encrypt, caps|pfn, msg)
			} else {
				// No noise message yet, so send without CapPerFrameNoise, or the peer would open a nil
				// handshake. The responder sends msg2 from handlePacket, and the initiator retransmits.
				packet = routing.MakeHandshakePacket(rule.NextRouteID(), encrypt, caps)
			}
		} else {
			packet = routing.MakeHandshakePacket(rule.NextRouteID(), encrypt, caps)
		}

		err := rg.writePacket(ctx, tp, packet, rule.KeyRouteID())
		if err == nil {
			rg.logger.Debugf("Sent handshake via transport %v", tp.Entry.ID)
			return nil
		}

		rg.logger.Debugf("Failed to send handshake via transport %v: %v [%v/%v]",
			tp.Entry.ID, err, i+1, len(rg.legs))
	}

	return ErrNoSuitableTransport
}
