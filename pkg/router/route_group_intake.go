// Package router pkg/router/route_group_intake.go c2-net-routing
package router

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// handlePacket queues a packet for serveIntake and never blocks, dropping it if the queue
// is full. Close packets run inline so a parked worker or full queue cannot lose them.
func (rg *RouteGroup) handlePacket(packet routing.Packet) error {
	// An inbound packet moves the ack frontier, so record receive activity and wake parked
	// gated loops. The grace period stops them parking per packet during a download.
	rg.lastRecv.Store(time.Now().UnixNano())
	rg.signalServiceWake()

	if packet.Type() == routing.ClosePacket {
		return rg.handlePacketNow(packet)
	}

	select {
	case <-rg.closed:
		return io.ErrClosedPipe
	case <-rg.remoteClosed:
		return io.ErrClosedPipe
	default:
	}

	select {
	case rg.inCh <- packet:
		return nil
	default:
		rg.noteIntakeDrop(packet)
		return nil
	}
}

// serveIntake handles this group's queued packets in order, one worker per group, so a
// blocked handler (full readCh, rg.mu) only stalls this group.
func (rg *RouteGroup) serveIntake() {
	defer close(rg.intakeDone)
	for {
		select {
		case <-rg.closed:
			return
		case <-rg.remoteClosed:
			rg.intakeDrain()
			return
		case packet := <-rg.inCh:
			rg.intakeHandle(packet)
		}
	}
}

// intakeDrain handles the packets that arrived before the peer's close, which
// skips the queue. Without it the reader sees an end with data missing.
func (rg *RouteGroup) intakeDrain() {
	for !rg.isClosed() {
		select {
		case packet := <-rg.inCh:
			rg.intakeHandle(packet)
		default:
			return
		}
	}
}

func (rg *RouteGroup) intakeHandle(packet routing.Packet) {
	if err := rg.handlePacketNow(packet); err != nil {
		rg.logger.WithError(err).
			Debugf("Intake worker failed to handle %s packet", packet.Type())
	}
}

// earlyDataMax bounds the data packets held until the handshake.
const earlyDataMax = 256

func (rg *RouteGroup) handshakeComplete() bool {
	select {
	case <-rg.handshakeProcessed:
		return true
	default:
		return false
	}
}

// earlyDataHold keeps a data packet that overtook the handshake, or arrived
// after a lost one, until the handshake says how to read it.
func (rg *RouteGroup) earlyDataHold(packet routing.Packet) {
	if len(rg.earlyData) >= earlyDataMax {
		rg.noteIntakeDrop(packet)
		return
	}
	rg.earlyData = append(rg.earlyData, packet)
}

// earlyDataDeliver hands on the held packets. Intake worker only.
func (rg *RouteGroup) earlyDataDeliver() {
	held := rg.earlyData
	rg.earlyData = nil
	for _, packet := range held {
		if err := rg.handleDataPacket(packet); err != nil {
			rg.logger.WithError(err).Debug("Failed to handle data that came before the handshake")
			return
		}
	}
}

// closeCorrupt ends the group after a frame failed its delivery check. The
// frame was acked and is not sent again, so the stream cannot be made whole.
func (rg *RouteGroup) closeCorrupt() {
	go func() {
		if err := rg.Close(); err != nil {
			rg.logger.WithError(err).Debug("Closing after a delivery CRC mismatch")
		}
	}()
}

// noteIntakeDrop counts a packet dropped by a full intake queue and warns at
// most once per intakeWarnInterval for this group.
func (rg *RouteGroup) noteIntakeDrop(packet routing.Packet) {
	drops := rg.intakeDrops.Add(1)

	now := time.Now().UnixNano()
	last := rg.intakeWarnAt.Load()
	if now-last < int64(intakeWarnInterval) || !rg.intakeWarnAt.CompareAndSwap(last, now) {
		return
	}

	rg.logger.WithField("drops", drops).
		WithField("type", packet.Type().String()).
		WithField("capacity", cap(rg.inCh)).
		Warn("Dropping inbound packet: route group intake queue full (application not reading)")
}

// intakeQueue is the depth, capacity and lifetime drop count of the group's
// inbound intake queue.
func (rg *RouteGroup) intakeQueue() (queue, capacity int, drops uint64) {
	return len(rg.inCh), cap(rg.inCh), rg.intakeDrops.Load()
}

// handlePacketNow handles a packet synchronously. It may block on readCh or rg.mu, so the
// router's shared loop must not call it.
func (rg *RouteGroup) handlePacketNow(packet routing.Packet) error {
	switch packet.Type() {
	case routing.ClosePacket:
		closeCode, err := closeCodeFromPacket(packet)
		if err != nil {
			return err
		}
		return rg.handleClosePacket(closeCode)
	case routing.DataPacket:
		// In-band mux control rides a DataPacket. Dispatch it before anything treats it as app
		// data, so it never reaches the reorder buffer, SACK tracker or delivery CRC.
		if rg.isMuxControlPacket(packet) {
			return rg.handleMuxControlFrame(packet)
		}
		if !rg.handshakeComplete() {
			rg.earlyDataHold(packet)
			return nil
		}
		return rg.handleDataPacket(packet)
	case routing.RepairPacket:
		return rg.handleRepairPacket(packet)
	case routing.LegStatePacket:
		return rg.handleLegStatePacket(packet)
	case routing.DirectionPacket:
		return rg.handleDirectionPacket(packet)
	case routing.LegRehomePacket:
		return rg.handleLegRehomePacket(packet)
	case routing.HandshakePacket:
		// A handshake on an aux leg proves the peer registered its rule, so we may send on it.
		// Without this a bulk sender never learns it can use its aux legs.
		if rg.mux != nil {
			rg.mu.Lock()
			rid := packet.RouteID()
			readyLeg := rg.legByConsumeRuleLocked(rid)
			rg.mux.markLegReady(readyLeg)
			var bornStandby uuid.UUID
			if readyLeg > 0 && rg.mux.isLegStandby(readyLeg) {
				bornStandby = tpEntryID(rg.legs[readyLeg].tp)
			}
			rg.mu.Unlock()
			// A leg born standby never passed through a demote, so the peer was never
			// told. Sent after the unlock, since the write must not hold rg.mu.
			rg.sendLegStateByID(bornStandby, true)
		}
		firstHandshake := false
		rg.handshakeProcessedOnce.Do(func() {
			firstHandshake = true
			// first packet is handshake packet, so we're communicating with the new visor
			rg.encrypt = true
			if packet.Payload()[0] == 0 {
				rg.encrypt = false
			}

			// Extended capabilities negotiation
			remoteCaps := packet.HandshakeCapabilities()
			if remoteCaps&routing.CapMux != 0 {
				sack := remoteCaps&routing.CapSACK != 0
				rg.mux = newRouteMux(rg.logger, sack)
				// One holder for the group and its mux, so `route settings --app <n>`
				// moves the dataplane and the service loops together.
				rg.mux.knobHolder = rg.knobHolder
				// First-hop RTT says nothing about a multihop leg's far side, so give the mux the
				// end-to-end latency to pick the fastest leg.
				rg.mux.SetLegLatencyFn(rg.legEndToEndLatencyMs)
				// Record each move of the forward leg so `visor state --select diag` can explain it.
				rg.mux.SetForwardRehomeFn(rg.noteForwardRehome)
				// …and when a sustained upload widens it over that leg's
				// siblings, or the load subsides and it narrows back.
				rg.mux.SetForwardFanoutFn(rg.noteForwardFanout)
				// …and a leg cut to a probe (or given its share back) is
				// recorded there too, so a collapse onto one bad leg says so.
				rg.mux.SetLegProbeRulingFn(rg.noteLegProbeRuling)
				// SACK send-to-ack delays also feed shared-bottleneck detection, so it can rule during a
				// transfer instead of waiting for sbdMinSamples pongs.
				rg.mux.onLegDelaySample = rg.foldLegDelaySample
				// If a rotation engine is already wired, start new aux legs in standby. Set this before
				// syncLegs so it covers legs already present. The primary is always active.
				if rg.standbyNewLegs {
					rg.mux.SetStandbyNewLegs(true)
					rg.mux.SetStandbyFillsFloor(true)
				}
				// rg.legs already has the primary leg, and may have aux legs. Later
				// appends add their own record.
				rg.mu.Lock()
				rg.syncMuxLegsLocked()
				rg.mu.Unlock()
				rg.logger.Debug("Route multiplexing enabled (both peers support CapMux)")
				if sack {
					rg.logger.Debug("SACK retransmission enabled (both peers support CapSACK)")
					go rg.servicePacketLoop("sack", rg.cfg.KeepAliveInterval/2, rg.sackServiceFn, nil)
					// Tail-Loss Probe (RFC 8985) resends the in-flight tail after an idle PTO, since the
					// receiver cannot report a lost burst tail. No-op when the retransmit buffer is empty.
					go rg.serviceKnobLoopGated("tlp", routersettings.TLPCheckInterval, rg.tlpServiceFn, rg.muxDormant)
					// HoL retransmit uses the SACK channel, so it needs SACK and CapHOLRetx on both peers.
					if remoteCaps&routing.CapHOLRetx != 0 {
						rg.mux.holRetxEnabled = true
						rg.logger.Debug("Proactive HoL retransmit enabled (both peers support CapHOLRetx)")
					}
				}

				// With CapLegState on both ends, a park or promote is mirrored so the peer stops striping
				// onto a parked leg. A peer without it never gets a LegStatePacket.
				if remoteCaps&routing.CapLegState != 0 {
					rg.mux.legStateEnabled = true
					rg.logger.Debug("Leg-state signaling enabled (both peers support CapLegState)")
					if !rg.initiator {
						// The initiator owns the active set, so the acceptor keeps aux legs in standby until
						// mirrored. Otherwise it sprays downloads across every leg and the reorder wedges.
						rg.mux.SetStandbyNewLegs(true)
						rg.mux.parkAllAuxStandby()
					}
				}

				// With CapUniDir on both ends, each sends only on its direction's legs (initiator upload on
				// direct, acceptor download on multihop), so the directions use disjoint legs.
				if remoteCaps&routing.CapUniDir != 0 {
					rg.mux.setDirectional(rg.initiator, rg.desc.DstPK(), rg.desc.SrcPK())
					rg.logger.Debug("Unidirectional send selection enabled (both peers support CapUniDir)")
				}

				// With CapLegRehome on both ends, a standby group's chain can become our mux leg without a
				// setup-node dial. Inert until asked for, see leg_rehome.go.
				if remoteCaps&routing.CapLegRehome != 0 {
					rg.mux.legRehomeEnabled = true
					rg.logger.Debug("Leg re-home enabled (both peers support CapLegRehome)")
				}

				// Needs CapDeliveryCRC on both ends and our own wish, checked here too so a group born with
				// it off never strips a trailer. Data frames then carry CRC32C over (seq || payload).
				if remoteCaps&routing.CapDeliveryCRC != 0 && DeliveryCRCAdvertised() {
					rg.mux.deliveryCRC = true
					rg.mux.onDeliveryCorrupt = rg.closeCorrupt
					rg.mux.groupPort = rg.desc.SrcPort()
					rg.logger.Debug("Delivery CRC enabled (both peers support CapDeliveryCRC)")
				}

				// FEC needs CapMux and CapFEC on both ends, with no flag gate. It rebuilds gap-blocked
				// frames from repair frames on fast legs.
				if remoteCaps&routing.CapFEC != 0 {
					rg.mux.fecEnabled = true
					rg.mux.fecInit()
					if rg.mux.fecEnabled {
						rg.logger.Debug("FEC enabled (both peers support CapFEC)")
						// Tail protection: flush a pending partial block on idle so
						// the final <K frames of a transfer gain repair coverage.
						go rg.servicePacketLoop("fec-flush", fecDefaultIdleFlush, rg.fecFlushServiceFn, nil)
					}
				}

				// Wire per-frame noise synchronously so perFrameNoiseActive is set before
				// handshakeProcessed closes and saveRouteGroupRules decides about EncryptConn.
				if rg.perFrameNoiseWant && rg.encrypt && remoteCaps&routing.CapPerFrameNoise != 0 {
					noiseMsg := packet.HandshakeNoisePayload()
					if rg.initiator {
						// Reverse handshake: process the responder's msg2 (our ns
						// exists from sending msg1) and wire on completion.
						if rg.ns != nil {
							if err := rg.ns.ProcessHandshakeMessage(noiseMsg); err != nil {
								rg.logger.Warnf("per-frame noise: process responder msg2 failed: %v", err)
							} else if rg.ns.HandshakeFinished() {
								rg.wirePerFrameNoise()
							}
						}
					} else {
						// Process msg1 and build msg2, which wires the cipher and mux now. Send the reverse
						// handshake from a goroutine so the router read loop never blocks.
						if ns, err := noise.New(noise.HandshakeKK, rg.nsConf); err != nil {
							rg.logger.Warnf("per-frame noise: session create failed: %v", err)
						} else {
							rg.ns = ns
							if err := rg.ns.ProcessHandshakeMessage(noiseMsg); err != nil {
								rg.logger.Warnf("per-frame noise: process initiator msg1 failed: %v", err)
								rg.ns = nil
							} else if _, err := rg.nextPerFrameNoiseMsg(); err != nil {
								rg.logger.Warnf("per-frame noise: produce responder msg2 failed: %v", err)
								rg.ns = nil
							} else {
								go func() {
									if err := rg.sendHandshake(rg.encrypt); err != nil {
										rg.logger.Debugf("per-frame noise: reverse handshake send failed: %v", err)
									}
								}()
							}
						}
					}
				}
			}

			close(rg.handshakeProcessed)
		})
		if firstHandshake {
			defer rg.earlyDataDeliver()
		}
		// A duplicate forward handshake means our reverse ack was likely lost, so the responder
		// resends it, from a goroutine and never while holding rg.mu.
		if !firstHandshake && !rg.initiator {
			go func() {
				if err := rg.sendHandshake(rg.encrypt); err != nil {
					rg.logger.Debugf("Failed to re-ack duplicate handshake: %v", err)
				}
			}()
		}
	case routing.PingPacket:
		return rg.handlePingPacket(packet)
	case routing.PongPacket:
		return rg.handlePongPacket(packet)
	case routing.ErrorPacket:
		return rg.handleErrorPacket(packet)
	case routing.SACKPacket:
		return rg.handleSACKPacket(packet)
	}

	return nil
}

func (rg *RouteGroup) handleDataPacket(packet routing.Packet) (err error) {
	// The reader has been told the end, so drop late packets.
	if chanClosed(rg.intakeDone) {
		return nil
	}

	// Safety net only. An unexpected panic here drops the packet instead of crashing the visor.
	// readCh is not closed, so send-on-closed cannot happen.
	defer func() {
		if r := recover(); r != nil {
			rg.logger.WithField("recover", r).Debug("handleDataPacket: recovered from panic")
			err = io.ErrClosedPipe
		}
	}()

	rg.networkStats.AddBandwidthReceived(uint64(packet.Size()))

	// Resolve the arrival leg from the consume rule the packet came in on, and
	// keep its record: the index is stale once rg.mu is released.
	var arrivalLeg *muxLeg
	if rg.mux != nil {
		rg.mu.Lock()
		idx := rg.legByConsumeRuleLocked(packet.RouteID())
		arrivalLeg = rg.mux.legAt(idx)
		arrivalLeg.recordRecv(uint64(packet.Size()))
		// Inbound traffic on a leg proves the peer registered its rule
		// for this leg, so it is now safe to send on it.
		rg.mux.markLegReady(idx)
		rg.mu.Unlock()
	}

	if rg.mux != nil {
		seq := packet.SequenceNumber()
		data := packet.DataPayloadAfterSeq()

		// arrivalLeg lets deliverData credit this leg's UNIQUE payload share
		// (first arrival of a seq), the confound-free per-direction attribution.
		delivered, gapDetected := rg.mux.deliverData(arrivalLeg, seq, data)

		// Gaps are normal with mux, so rate-limit the SACK or reordering sends thousands a second.
		if gapDetected && rg.mux.shouldSendSACK() {
			go rg.sendSACK() //nolint:errcheck
		} else if len(delivered) > 0 {
			// Delayed ack for in-order data (RFC 1122 spirit). Relying on the 15s periodic SACK causes
			// spurious retransmits on trickle traffic and starves the ack-delay samples.
			rg.scheduleDelayedAck()
		}

		// CapHOLRetx. After the frontier is gap-blocked about one fast-leg RTT, send a SACK so the
		// sender resends it on a fast leg. Rate-limited via holSACKNano.
		if rg.mux.holRetxEnabled && rg.mux.reorderPending() > 0 {
			rg.mu.Lock()
			fastMs := rg.mux.fastestLegLatency(rg.legs)
			rg.mu.Unlock()
			interval := rg.mux.holPerSeqInterval(fastMs)
			if rg.mux.gapAge() > rg.mux.holGapThreshold(fastMs) && rg.mux.shouldSendHolSACK(interval) {
				go rg.sendSACK() //nolint:errcheck
			}
		}

		for _, d := range delivered {
			// An empty payload is FEC tail padding, since Write rejects len 0. Drop it so the app
			// does not see a 0-byte read.
			if len(d) == 0 {
				continue
			}
			if err := rg.deliver(d); err != nil {
				return err
			}
		}
		return nil
	}

	// Legacy path: deliver payload directly
	return rg.deliver(packet.Payload())
}

// deliver hands d to the reader and waits while the reader is paused. d is
// already acknowledged, so dropping it would leave a hole in the stream.
func (rg *RouteGroup) deliver(d []byte) error {
	select {
	case <-rg.closed:
		return io.ErrClosedPipe
	case <-rg.intakeDone:
		return io.ErrClosedPipe
	case rg.readCh <- d:
		return nil
	}
}

// handleRepairPacket records a FEC repair symbol and delivers frames now recoverable, in
// order. It is ignored if the group did not negotiate FEC.
func (rg *RouteGroup) handleRepairPacket(packet routing.Packet) error {
	if rg.mux == nil || !rg.mux.fecEnabled {
		return nil
	}
	rg.mux.fecRepairBytesRecv.Add(uint64(packet.Size()))
	// Find the arrival leg by route ID and credit its recv and repair counters, so repair
	// overhead shows in per-leg telemetry.
	rg.mu.Lock()
	leg := rg.mux.legAt(rg.legByConsumeRuleLocked(packet.RouteID()))
	leg.recordRecv(uint64(packet.Size()))
	leg.recordRepair(uint64(packet.Size()))
	rg.mu.Unlock()
	delivered := rg.mux.fecOnRecvRepair(packet.RepairBlockID(), packet.RepairIndex(), packet.RepairSymLen(), packet.RepairSymbol())
	for _, d := range delivered {
		if len(d) == 0 { // FEC padding frame — advances the frontier, not app data
			continue
		}
		if err := rg.deliver(d); err != nil {
			return err
		}
	}
	return nil
}

// handleLegStatePacket mirrors the peer's leg standby choice, matching the leg by route ID.
// Ignored without CapLegState. Never parks leg 0.
func (rg *RouteGroup) handleLegStatePacket(packet routing.Packet) error {
	if rg.mux == nil || !rg.mux.legStateEnabled {
		return nil
	}
	standby := packet.LegStateStandby()
	// Resolve the leg and flip it under one lock, so the flag lands on the leg
	// the packet arrived on.
	rg.mu.Lock()
	idx := rg.legByConsumeRuleLocked(packet.RouteID())
	if idx < 0 {
		rg.mu.Unlock()
		return nil // no matching leg (already pruned / unknown route)
	}
	tp, legs := rg.legs[idx].tp, len(rg.legs)
	hops := append([]routing.Hop(nil), rg.legHopsLocked(tpEntryID(tp))...)
	// The peer resends its whole set every legStateResyncInterval, so only a change is an
	// event. Otherwise the 256-deep ring floods.
	changed := rg.mux.isLegStandby(idx) != standby
	rg.mux.setLegStandby(idx, standby)
	rg.mu.Unlock()
	rg.notePeerLegState(tpEntryID(tp), standby)
	if rg.logger != nil {
		rg.logger.Debugf("LegState: peer marked leg %d %s", idx, map[bool]string{true: "standby", false: "active"}[standby])
	}
	if changed {
		// A park or promote from the far end changes which legs carry traffic, so record it.
		kind, reason := MuxEventLegPromoted, "peer-mirrored promote: the remote end marked this leg active (CapLegState)"
		if standby {
			kind, reason = MuxEventLegParked, "peer-mirrored park: the remote end marked this leg standby (CapLegState)"
		}
		rg.noteLegEvent(kind, reason, MuxByPeer, idx, legs, tp, hops)
	}
	return nil
}

// notePeerLegState records whether the leg is standby because the peer said so, so our
// resync does not echo it back and pin it. A promote clears the record.
func (rg *RouteGroup) notePeerLegState(id uuid.UUID, standby bool) {
	if id == uuid.Nil {
		return
	}
	rg.peerParkMu.Lock()
	defer rg.peerParkMu.Unlock()
	if !standby {
		delete(rg.peerParkedLegs, id)
		return
	}
	if rg.peerParkedLegs == nil {
		rg.peerParkedLegs = make(map[uuid.UUID]struct{})
	}
	rg.peerParkedLegs[id] = struct{}{}
}

// legParkedByPeer reports whether the standby state of the leg on transport id
// was mirrored from the peer rather than decided here.
func (rg *RouteGroup) legParkedByPeer(id uuid.UUID) bool {
	rg.peerParkMu.Lock()
	defer rg.peerParkMu.Unlock()
	_, ok := rg.peerParkedLegs[id]
	return ok
}

// forgetPeerPark drops the peer park of the leg on transport id, which has
// left the group. Caller may hold rg.mu.
func (rg *RouteGroup) forgetPeerPark(id uuid.UUID) {
	rg.peerParkMu.Lock()
	delete(rg.peerParkedLegs, id)
	rg.peerParkMu.Unlock()
}

// SetDirectionPin pins the direction (auto releases) and signals the peer on leg 0, which
// is never standby. Errors without CapUniDir. Old peers ignore it (best-effort).
func (rg *RouteGroup) SetDirectionPin(mode byte) error {
	if mode > routing.DirectionPinFlipped {
		return fmt.Errorf("invalid direction pin mode %d", mode)
	}
	if rg.mux == nil || !rg.mux.isDirectional() {
		return errors.New("route group is not directional (CapUniDir not negotiated)")
	}
	rg.mux.setFlipPin(mode)
	rg.logger.Infof("direction-pin: local pin set to %q", flipPinString(mode))

	rg.mu.Lock()
	var tp *transport.ManagedTransport
	var rule routing.Rule
	if len(rg.legs) > 0 {
		tp = rg.legs[0].tp
		rule = rg.legs[0].fwd
	}
	rg.mu.Unlock()
	if tp == nil || rule == nil {
		return nil // pin applied locally; no leg to signal on
	}
	packet := routing.MakeDirectionPacket(rule.NextRouteID(), mode)
	if err := rg.writePacket(context.Background(), tp, packet, rule.KeyRouteID()); err != nil {
		rg.logger.WithError(err).Warn("direction-pin: failed to signal peer (pin applied locally only)")
	}
	return nil
}

// handleDirectionPacket mirrors the peer's direction pin and stops our flip controller
// (auto resumes it). Ignored unless the group is directional.
func (rg *RouteGroup) handleDirectionPacket(packet routing.Packet) error {
	if rg.mux == nil || !rg.mux.isDirectional() {
		return nil
	}
	mode := packet.DirectionMode()
	if mode > routing.DirectionPinFlipped {
		return nil // unknown mode from a newer peer — ignore, keep current state
	}
	rg.mux.setFlipPin(mode)
	rg.logger.Infof("direction-pin: peer pinned direction mapping to %q", flipPinString(mode))
	return nil
}

func (rg *RouteGroup) handleErrorPacket(packet routing.Packet) error {

	// The remote is closed, so drop late packets rather than panic writing to readCh.
	if rg.isRemoteClosed() {
		return nil
	}

	rg.SetError(errors.New((string(packet.Payload()))))
	return nil
}

func (rg *RouteGroup) handlePingPacket(packet routing.Packet) error {
	payload := packet.Payload()

	timestamp := binary.BigEndian.Uint64(payload)
	throughput := binary.BigEndian.Uint64(payload[8:])

	rg.logger.WithField("func", "RouteGroup.handlePingPacket").Tracef("Throughput is around %d", throughput)

	rg.networkStats.SetUploadSpeed(uint32(throughput)) //nolint: gosec

	return rg.sendPong(int64(timestamp)) //nolint: gosec
}

func (rg *RouteGroup) handlePongPacket(packet routing.Packet) error {
	payload := packet.Payload()

	sentAtMs := binary.BigEndian.Uint64(payload)

	// A pong for a leg probe proves that leg's round trip works, whatever its latency value,
	// so mark it alive before the latency sanity check (issue #2).
	var pongLegID uuid.UUID
	var pongLegOK bool
	rg.legLivenessMu.Lock()
	if legID, ok := rg.inflightPings[int64(sentAtMs)]; ok { //nolint: gosec
		rg.legPongSeen[legID] = true
		delete(rg.inflightPings, int64(sentAtMs)) //nolint: gosec
		pongLegID, pongLegOK = legID, true
	}
	rg.legLivenessMu.Unlock()

	ms := sentAtMs % 1000
	sentAt := time.Unix(int64(sentAtMs/1000), int64(ms)*int64(time.Millisecond)).UTC() //nolint: gosec

	// Use fractional milliseconds for sub-ms precision (e.g. 1.2 ms)
	latencyMs := float64(time.Now().UTC().Sub(sentAt).Microseconds()) / 1000.0

	rg.logger.WithField("func", "RouteGroup.handlePongPacket").Tracef("Latency is around %.1f ms", latencyMs)

	// Pongs match no specific ping, so one delayed by sleep or a full queue reads 30+ s.
	// Reject it before stats, MeasureLatency or the transport see it.
	if latencyMs <= 0 || latencyMs > transport.MaxReasonableRTTMs {
		return nil
	}

	// Fold the end-to-end round trip into the leg's EWMA. It drives slowest-leg eviction and
	// fastest-leg retransmit better than first-hop RTT.
	if pongLegOK {
		const alpha = 0.3
		rg.legLivenessMu.Lock()
		if prev, ok := rg.legE2ELatency[pongLegID]; ok {
			rg.legE2ELatency[pongLegID] = alpha*latencyMs + (1-alpha)*prev
		} else {
			rg.legE2ELatency[pongLegID] = latencyMs
		}
		// The raw sample feeds the OWD-variation window for shared-bottleneck detection (RFC 8382).
		w := rg.legOWD[pongLegID]
		if w == nil {
			w = newSBDWindow()
			rg.legOWD[pongLegID] = w
		}
		w.push(latencyMs)
		// The raw sample also feeds a windowed minimum, the load-robust latency the band judges on.
		if rg.legRTTWin == nil {
			rg.legRTTWin = make(map[uuid.UUID]*legRTTWindow)
		}
		mw := rg.legRTTWin[pongLegID]
		if mw == nil {
			mw = &legRTTWindow{}
			rg.legRTTWin[pongLegID] = mw
		}
		mw.push(latencyMs, time.Now())
		e2e := rg.legE2ELatency[pongLegID]
		rg.legLivenessMu.Unlock()
		// The mux loss detectors need this end-to-end latency, not the first-hop RTT
		// (see routeMux.legDelayBasisMs).
		if rg.mux != nil {
			rg.mux.setLegE2ERTT(pongLegID, e2e)
		}
	}

	rg.networkStats.SetLatency(uint32(latencyMs)) //nolint: gosec

	// If there's a pending synchronous measurement, send the result
	rg.pendingPongMu.Lock()
	if rg.pendingPongCh != nil {
		select {
		case rg.pendingPongCh <- latencyMs:
		default:
			// Channel full or closed, ignore
		}
	}
	rg.pendingPongMu.Unlock()

	// Propagate ping latency to the underlying transport so it gets
	// reported to TPD during re-registration.
	rg.mu.Lock()
	if len(rg.legs) > 0 && rg.legs[0].tp != nil {
		rg.legs[0].tp.SetLatency(latencyMs)
	}
	rg.mu.Unlock()

	return nil
}
