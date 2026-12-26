// Package transport pkg/transport/vstream_relay.go c2-net-transport
//
// Visor-as-relay for VStreamMux: a visor forwards a signed, PK-addressed
// SYN to a third party it has a direct (non-dmsg) transport to, then
// byte-splices the two legs — the skynet analog of the dmsg server's
// forwardViaPeer/bridgeStream. Always on, bounded, not configurable off.
package transport

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/routing"
)

// relayKey identifies one leg of a bridged stream: the wire streamID on a
// specific transport. Both directions are registered in VStreamMux.relays,
// each pointing at its peer leg.
type relayKey struct {
	tp       uuid.UUID
	streamID uint64
}

func (m *VStreamMux) lookupRelayLeg(k relayKey) (relayKey, bool) {
	m.relaysMu.Lock()
	peer, ok := m.relays[k]
	m.relaysMu.Unlock()
	return peer, ok
}

func (m *VStreamMux) registerRelayLeg(in, out relayKey) {
	m.relaysMu.Lock()
	m.relays[in] = out
	m.relays[out] = in
	m.relaysMu.Unlock()
	m.relayCount.Add(1)
}

// teardownRelayLeg removes both directions of a bridged stream and drops the
// live-relay count once. It reports whether the pair was still there.
func (m *VStreamMux) teardownRelayLeg(a, b relayKey) bool {
	m.relaysMu.Lock()
	_, ok := m.relays[a]
	if ok {
		delete(m.relays, a)
		delete(m.relays, b)
	}
	m.relaysMu.Unlock()
	if ok {
		m.relayCount.Add(-1)
	}
	return ok
}

// relayLegsOn returns the bridged pairs that use transport tpID.
func (m *VStreamMux) relayLegsOn(tpID uuid.UUID) [][2]relayKey {
	m.relaysMu.Lock()
	defer m.relaysMu.Unlock()
	var legs [][2]relayKey
	for a, b := range m.relays {
		if a.tp == tpID || b.tp == tpID {
			legs = append(legs, [2]relayKey{a, b})
		}
	}
	return legs
}

// relayForwardTimeout bounds one forwarded frame. The forward runs in the read
// loop of the inbound transport, so everything else on it waits meanwhile.
const relayForwardTimeout = 10 * time.Second

// closeRelaysAfterFailure ends a bridged stream that lost a frame. After a
// timeout all streams over out go, so the read loop does not wait for each.
func (m *VStreamMux) closeRelaysAfterFailure(in, out relayKey, cause error) {
	legs := [][2]relayKey{{in, out}}
	if errors.Is(cause, context.DeadlineExceeded) {
		legs = append(legs, m.relayLegsOn(out.tp)...)
	}
	for _, ab := range legs {
		if !m.teardownRelayLeg(ab[0], ab[1]) {
			continue
		}
		go m.forwardRelayFrame(ab[0], VStreamFlagFin, nil) //nolint:errcheck
		go m.forwardRelayFrame(ab[1], VStreamFlagFin, nil) //nolint:errcheck
	}
}

// forwardRelayFrame emits a base-format DATA/FIN frame to the peer leg. The
// senderPK field is set to this relay's local PK (it is ignored by the
// receiver for DATA/FIN, which key on streamID alone).
func (m *VStreamMux) forwardRelayFrame(peer relayKey, flags byte, data []byte) error {
	tp, err := m.tm.GetTransportByID(peer.tp)
	if err != nil {
		m.log.WithError(err).Debug("vstream relay: peer transport gone; dropping frame")
		return err
	}
	localPK := m.localPK()
	payload := make([]byte, VStreamHeaderSize+len(data))
	binary.BigEndian.PutUint64(payload[:8], peer.streamID)
	copy(payload[8:41], localPK[:])
	payload[41] = flags
	copy(payload[VStreamHeaderSize:], data)
	if err := m.writePayload(tp, payload); err != nil {
		m.log.WithError(err).Debug("vstream relay: forward frame failed")
		return err
	}
	return nil
}

// handleRelaySyn processes an inbound SYN carrying the Relay flag: it verifies
// the originator's signature, then either terminates locally (this visor is
// the destination) or forwards to a directly-connected destination peer.
func (m *VStreamMux) handleRelaySyn(mt *ManagedTransport, wireID uint64, senderPK cipher.PubKey, flags byte, payload []byte) {
	if len(payload) < vstreamRelaySynHeaderSize {
		m.log.Warn("vstream relay: short relay SYN; dropping")
		return
	}
	var dstPK cipher.PubKey
	copy(dstPK[:], payload[42:75])
	originID := binary.BigEndian.Uint64(payload[75:83])
	var sig cipher.Sig
	copy(sig[:], payload[83:vstreamRelaySynHeaderSize])

	// The originator (senderPK) must have signed (originID||senderPK||dstPK),
	// so a relay can't be tricked into forwarding a spoofed source and the
	// destination can attribute the stream to the real origin.
	if err := cipher.VerifyPubKeySignedPayload(senderPK, sig, relaySigPayload(originID, senderPK, dstPK)); err != nil {
		m.log.WithError(err).Warn("vstream relay: bad SYN signature; dropping")
		return
	}

	// Destination is this visor — terminate locally, attributing the stream
	// to the true origin (senderPK), not the relay we received it from.
	if dstPK == m.localPK() {
		stream := &VStream{
			id:       wireID,
			remotePK: senderPK,
			tpID:     mt.Entry.ID,
			rq:       newFrameQueue(),
			closed:   make(chan struct{}),
			mux:      m,
		}
		m.streamsMu.Lock()
		m.streams[streamKey{mt.Entry.ID, wireID}] = stream
		m.streamsMu.Unlock()
		// The handshake waits on the origin, so it must not hold the read loop.
		go func() {
			if err := stream.secure(false); err != nil {
				m.log.WithError(err).Debug("vstream relay: dropping relayed stream")
				return
			}
			m.offerIncoming(stream, "incoming (relayed) stream")
		}()
		return
	}

	// 1-hop guard: never re-forward an already-relayed SYN (mirrors dmsg's
	// ss.isPeer). Combined with "forward only to a directly-connected dst",
	// this bounds a relayed stream to a single relay hop.
	if flags&VStreamFlagRelayed != 0 {
		m.log.Warn("vstream relay: refusing to re-forward already-relayed SYN (1-hop)")
		m.refuseRelaySyn(mt, wireID)
		return
	}
	if m.relayCount.Load() >= int64(m.maxRelays) {
		m.log.Warn("vstream relay: at relay-stream capacity; dropping")
		m.refuseRelaySyn(mt, wireID)
		return
	}
	outTp := m.findDirectTransport(dstPK)
	if outTp == nil {
		m.log.WithField("dst", dstPK.String()).Debug("vstream relay: no direct transport to dst; dropping")
		m.refuseRelaySyn(mt, wireID)
		return
	}

	outID := m.nextIDFor(outTp.Remote())
	inKey := relayKey{tp: mt.Entry.ID, streamID: wireID}
	outKey := relayKey{tp: outTp.Entry.ID, streamID: outID}
	m.registerRelayLeg(inKey, outKey)

	// Forward the SYN with the origin's PK + signature preserved and the
	// Relayed flag set; streamID is remapped to a fresh local id (outID) so
	// ids from different inbound transports can't collide on the outbound.
	if err := m.sendRelaySyn(outTp, outID, senderPK, dstPK, originID, sig, true); err != nil {
		m.log.WithError(err).Warn("vstream relay: forward SYN failed")
		m.teardownRelayLeg(inKey, outKey)
		m.refuseRelaySyn(mt, wireID)
		return
	}
	m.log.WithField("origin", senderPK.String()).
		WithField("dst", dstPK.String()).
		Debug("vstream relay: bridging stream")
}

// DialThroughRelay opens a virtual stream to dstPK via a relay visor
// (relayPK) that this node has a direct transport to. The SYN is signed so
// the relay and the destination can verify the origin, and the stream is
// encrypted end to end with dstPK before it is returned.
func (m *VStreamMux) DialThroughRelay(relayPK, dstPK cipher.PubKey, appName string) (*VStream, error) {
	relayTp := m.findDirectTransport(relayPK)
	if relayTp == nil {
		return nil, fmt.Errorf("vstream: no non-DMSG transport to relay %s", relayPK.String())
	}
	if hook := m.loadDirectDialHook(); hook != nil {
		if err := hook(relayPK, string(relayTp.Type()), appName, true); err != nil {
			return nil, err
		}
	}

	id := m.nextIDFor(relayTp.Remote())
	sig, err := cipher.SignPayload(relaySigPayload(id, m.localPK(), dstPK), m.tm.Conf.SecKey)
	if err != nil {
		return nil, fmt.Errorf("vstream: sign relay SYN: %w", err)
	}

	stream := &VStream{
		id:       id,
		remotePK: dstPK,
		tpID:     relayTp.Entry.ID,
		rq:       newFrameQueue(),
		closed:   make(chan struct{}),
		mux:      m,
	}
	m.streamsMu.Lock()
	m.streams[streamKey{relayTp.Entry.ID, id}] = stream
	m.streamsMu.Unlock()

	// originID == id: the origin's own stream id, preserved end-to-end so the
	// destination verifies the signature after the relay remaps streamID.
	if err := m.sendRelaySyn(relayTp, id, m.localPK(), dstPK, id, sig, false); err != nil {
		stream.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("vstream: send relay SYN: %w", err)
	}
	if err := stream.secure(true); err != nil {
		return nil, err
	}
	return stream, nil
}

// sendRelaySyn writes an extended relay SYN on the given transport.
func (m *VStreamMux) sendRelaySyn(tp *ManagedTransport, wireID uint64, senderPK, dstPK cipher.PubKey, originID uint64, sig cipher.Sig, relayed bool) error {
	flags := byte(VStreamFlagSyn | VStreamFlagRelay)
	if relayed {
		flags |= VStreamFlagRelayed
	}
	payload := make([]byte, vstreamRelaySynHeaderSize)
	binary.BigEndian.PutUint64(payload[:8], wireID)
	copy(payload[8:41], senderPK[:])
	payload[41] = flags
	copy(payload[42:75], dstPK[:])
	binary.BigEndian.PutUint64(payload[75:83], originID)
	copy(payload[83:vstreamRelaySynHeaderSize], sig[:])
	return m.writePayload(tp, payload)
}

// writePayload frames payload as a route-ID-0 packet of this mux's type and
// writes it on tp.
func (m *VStreamMux) writePayload(tp *ManagedTransport, payload []byte) error {
	if len(payload) > math.MaxUint16 {
		return fmt.Errorf("vstream relay: frame of %d bytes exceeds the packet size field", len(payload))
	}
	pkt := make(routing.Packet, routing.PacketHeaderSize+len(payload))
	pkt[routing.PacketTypeOffset] = byte(m.packetType)
	binary.BigEndian.PutUint16(pkt[routing.PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(pkt[routing.PacketPayloadOffset:], payload)
	ctx, cancel := context.WithTimeout(context.Background(), m.forwardTimeout)
	defer cancel()
	return tp.WritePacket(ctx, pkt)
}

// findDirectTransport returns a live non-dmsg transport to pk, or nil.
func (m *VStreamMux) findDirectTransport(pk cipher.PubKey) *ManagedTransport {
	var target *ManagedTransport
	m.tm.WalkTransports(func(tp *ManagedTransport) bool {
		if tp.Remote() == pk && !tp.Closed() && tp.Type() != "dmsg" {
			target = tp
			return false
		}
		return true
	})
	return target
}

// relaySigPayload builds the signed message for a relay SYN:
// originID || senderPK || dstPK.
func relaySigPayload(originID uint64, sender, dst cipher.PubKey) []byte {
	buf := make([]byte, 8+33+33)
	binary.BigEndian.PutUint64(buf[:8], originID)
	copy(buf[8:41], sender[:])
	copy(buf[41:74], dst[:])
	return buf
}

// refuseRelaySyn answers a relay SYN this node will not carry with a FIN, so
// the origin fails at once and falls back instead of waiting out its handshake.
func (m *VStreamMux) refuseRelaySyn(mt *ManagedTransport, wireID uint64) {
	m.forwardRelayFrame(relayKey{tp: mt.Entry.ID, streamID: wireID}, VStreamFlagFin, nil) //nolint:errcheck,gosec
}

// relayE2ETimeout bounds the Noise handshake on a relayed stream. It matches
// the skynet handshake timeout the callers already apply.
var relayE2ETimeout = 8 * time.Second

// secure runs a Noise KK handshake with the ML-KEM hybrid over a relayed
// stream, so the relay that splices it sees only ciphertext. Both static keys
// are known: the origin signed the SYN, and it named the destination.
func (s *VStream) secure(initiator bool) error {
	ns, err := noise.KKAndSecp256k1(noise.Config{
		LocalPK:   s.mux.localPK(),
		LocalSK:   s.mux.tm.Conf.SecKey,
		RemotePK:  s.remotePK,
		Initiator: initiator,
	})
	if err != nil {
		s.Close() //nolint:errcheck,gosec
		return fmt.Errorf("vstream relay: prepare noise: %w", err)
	}
	rw := noise.NewReadWriter(rawVStream{s}, ns)
	if err := rw.Handshake(relayE2ETimeout); err != nil {
		s.Close() //nolint:errcheck,gosec
		return fmt.Errorf("vstream relay: noise handshake with %s: %w", s.remotePK, err)
	}
	s.e2e = rw
	return nil
}

// rawVStream is a stream's unencrypted frames as a net.Conn, the carrier for
// its Noise session. A deadline that has passed closes the stream, which is
// how a timed-out handshake unblocks.
type rawVStream struct{ s *VStream }

func (c rawVStream) Read(p []byte) (int, error)  { return c.s.readRaw(p) }
func (c rawVStream) Write(p []byte) (int, error) { return c.s.writeRaw(p) }
func (c rawVStream) Close() error                { return c.s.Close() }
func (c rawVStream) LocalAddr() net.Addr         { return vstreamAddr(c.s.mux.localPK()) }
func (c rawVStream) RemoteAddr() net.Addr        { return vstreamAddr(c.s.remotePK) }
func (c rawVStream) SetDeadline(t time.Time) error {
	if !t.After(time.Now()) {
		return c.s.Close()
	}
	return nil
}
func (c rawVStream) SetReadDeadline(t time.Time) error  { return c.SetDeadline(t) }
func (c rawVStream) SetWriteDeadline(t time.Time) error { return c.SetDeadline(t) }

type vstreamAddr cipher.PubKey

func (a vstreamAddr) Network() string { return "vstream" }
func (a vstreamAddr) String() string  { return cipher.PubKey(a).String() }
