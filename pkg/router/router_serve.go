// Package router pkg/router/router_serve.go c2-net-routing
// router_serve.go contains functions for serving and accepting routes.
package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// errRouteGroupInitializing marks a leg whose group is still being wrapped, so AcceptRoutes
// keeps its rules (#80).
var errRouteGroupInitializing = errors.New("noise route group already being initialized")

// perFrameNoiseEnabledDefault is on, since it activates only if both ends advertise it
// (docs/inverse_mux_per_frame_noise_rfc.md).
const perFrameNoiseEnabledDefault = true

// AcceptRoutes blocks for a setup node AddRules, saves the rules and returns the
// RoutingGroup.
func (r *router) AcceptRoutes(ctx context.Context) (net.Conn, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case conn := <-r.adopted:
			// An adopted leg reserve (leg_adopt.go), handshaked off this loop.
			return conn, nil
		case res := <-r.accepted:
			return res.conn, res.err
		case e, ok := <-r.accept:
			if !ok {
				return nil, &net.OpError{Op: "accept", Net: "skynet", Err: net.ErrClosed}
			}
			// The initiator stops waiting after handshakeAwaitTimeout, so an older
			// setup can only time out here and hold up the ones behind it.
			if !e.at.IsZero() && time.Since(e.at) > handshakeAwaitTimeout {
				r.acceptStale.Add(1)
				r.logger.Debugf("Dropping route setup for %s, queued %v ago", &e.rules.Desc, time.Since(e.at).Round(time.Second))
				continue
			}
			select {
			case r.acceptSem <- struct{}{}:
				// Wait for the handshake off this loop: one silent initiator must
				// not delay every other accept by handshakeAwaitTimeout.
				go func() {
					defer func() { <-r.acceptSem }()
					conn, err := r.acceptOne(ctx, e.rules)
					select {
					case r.accepted <- acceptResult{conn: conn, err: err}:
					case <-r.done:
						if conn != nil {
							_ = conn.Close() //nolint:errcheck
						}
					}
				}()
			default:
				return r.acceptOne(ctx, e.rules)
			}
		}
	}
}

// acceptOne saves one queued setup's rules and waits for its handshake.
func (r *router) acceptOne(ctx context.Context, rules routing.EdgeRules) (net.Conn, error) {
	if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
		return nil, fmt.Errorf("SaveRoutingRules: %w", err)
	}

	nsConf := noise.Config{
		LocalPK:   r.conf.PubKey,
		LocalSK:   r.conf.SecKey,
		RemotePK:  rules.Desc.SrcPK(),
		Initiator: false,
	}

	// Accept side wants datagram mode if the local port is registered (RegisterDatagramPort).
	datagram := r.isDatagramPort(rules.Desc.DstPort())
	nrg, err := r.saveRouteGroupRules(ctx, rules, nsConf, "", "", datagram)
	if err != nil {
		// These rules belong to an aux leg of an initializing group, so keep them (#80).
		if errors.Is(err, errRouteGroupInitializing) {
			r.logger.WithError(err).Debugf("Aux leg for initializing route group %s; leaving rules for adoption", &rules.Desc)
			return nil, err
		}
		// Clean up saved rules if route group setup fails
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
		return nil, fmt.Errorf("saveRouteGroupRules: %w", err)
	}

	nrg.rg.startOffServiceLoops()

	return nrg, nil
}

// Serve starts transport listening loop.
func (r *router) Serve(ctx context.Context) error {
	r.logger.Debug("Starting router")

	// Initialize cascade handler so visors can process cascade route
	// setup messages arriving on route ID 0 of any transport.
	trustedPKs := make([]cipher.PubKey, 0, len(r.trustedVisors))
	for pk := range r.trustedVisors {
		trustedPKs = append(trustedPKs, pk)
	}
	ch := NewCascadeHandler(r.logger, r.conf.PubKey, trustedPKs, r.rt, r.tm, r.IntroduceRules)
	ch.SetNoTransit(r.conf.NoTransit)
	ch.transitPaused = &r.transitPaused

	// The cascade handler receives ACKs, so share the dialer's ack registry with it and the
	// builder.
	if r.conf != nil {
		if sp, ok := r.conf.RouteGroupDialer.(cascadeSourceProvider); ok {
			if reg := sp.CascadeAckRegistry(); reg != nil {
				ch.acks = reg
				r.logger.Debug("Cascade handler sharing source-driven ack registry")
			}
		}
		// The source consumes the outermost cascade layer itself, since the first hop would reject
		// its signature.
		if os, ok := r.conf.RouteGroupDialer.(cascadeOriginSetter); ok {
			os.SetCascadeOrigin(ch)
			r.logger.Debug("Cascade handler wired as source-origin processor")
		}
	}

	r.tm.SetCascadeHandler(ch.HandlePacket)
	r.logger.WithField("trusted_rsns", len(trustedPKs)).Debug("Cascade handler registered")

	go r.serveTransportManager(ctx)

	go r.serveSetup()

	// Reclaim frames parked during the route-group registration window whose
	// route group never registers (see router_pending.go).
	go r.pending.runSweep(ctx, r.logger)

	// Reclaim aux mux legs buffered for a route group that never registers
	// (its setup handshake failed); see router_pending_legs.go, #80.
	go r.pendingLegs.runSweep(ctx, r.logger)

	return nil
}

// serveTransportManager is the visor's single inbound loop. Nothing it calls may block on
// one route group.
func (r *router) serveTransportManager(ctx context.Context) {
	for {
		// Check context before blocking on ReadPacket
		select {
		case <-ctx.Done():
			r.logger.Debug("Context canceled, stopping transport manager serve loop")
			return
		default:
		}

		packet, err := r.tm.ReadPacket()
		if err != nil {
			if err == transport.ErrNotServing {
				r.logger.WithError(err).Debug("Stopped reading packets")
				return
			}

			r.logger.WithError(err).Error("Stopped reading packets due to unexpected error.")
			return
		}

		if err := r.handleTransportPacket(ctx, packet); err != nil {
			if err == transport.ErrNotServing {
				r.logger.WithError(err).Warnf("Stopped serving Transport.")
				return
			}

			// Missing-rule errors are normal in teardown, so log them at debug, others at warn.
			if errors.Is(err, routing.ErrRuleNotFound) || errors.Is(err, errRouteDescNotExist) {
				r.intake.noteStale()
				r.logger.WithError(err).Debug("Dropped transport frame for stale route")
			} else {
				r.logger.Warnf("Failed to handle transport frame: %v", err)
			}
		}
	}
}

// setupProbeWait is how long a refused setup connection is watched for a
// request before it is closed.
const setupProbeWait = 2 * time.Second

// refuseSetup closes a setup conn from an untrusted key, reporting only ones that send a
// request, since self and hypervisor probes send none.
func (r *router) refuseSetup(conn net.Conn, remotePK cipher.PubKey) {
	probe := setupConnProbe(conn, setupProbeWait)
	closeErr := conn.Close()
	log := r.logger.WithField("remote_pk", remotePK).WithField("close_err", closeErr)
	if probe {
		log.Debug("Closed a probe of the setup port")
		return
	}
	log.Warn("Closing conn from untrusted setup node")
}

// setupConnProbe reports whether the remote closed conn within wait without
// sending anything.
func setupConnProbe(conn net.Conn, wait time.Duration) bool {
	_ = conn.SetReadDeadline(time.Now().Add(wait)) //nolint:errcheck
	n, err := conn.Read(make([]byte, 1))
	var ne net.Error
	return n == 0 && err != nil && !(errors.As(err, &ne) && ne.Timeout())
}

func (r *router) serveSetup() {
	for {
		// Check shutdown before blocking on AcceptStream
		select {
		case <-r.done:
			r.logger.Debug("Router closed, stopping setup serve loop")
			return
		default:
		}

		conn, err := r.sl.AcceptStream()
		if err != nil {
			log := r.logger.WithError(err)
			if errors.Is(err, dmsg.ErrEntityClosed) {
				log.Debug("Setup client stopped serving.")
				return
			}
			log.Error("Setup client stopped serving due to unexpected error.")
			return
		}

		remotePK := conn.RawRemoteAddr().PK
		if !r.SetupIsTrusted(remotePK) && r.directSetupPeer(remotePK) {
			go r.serveDirectSetup(conn, remotePK)
			continue
		}
		if !r.SetupIsTrusted(remotePK) {
			go r.refuseSetup(conn, remotePK)
			continue
		}

		r.logger.Debugf("handling setup request: setupPK(%s)", remotePK)

		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					logging.LogRecovered(r.logger, "router RPC handler", rec)
				}
				conn.Close() //nolint:errcheck,gosec
			}()
			conn.SetDeadline(time.Now().Add(2 * time.Minute)) //nolint:errcheck,gosec
			r.rpcSrv.ServeConn(conn)
		}()
	}
}

// awaitHandshakeAck waits for processed or ctx, calling retransmit every interval if set,
// to recover one lost handshake packet.
//
//gocyclo:ignore
func awaitHandshakeAck(ctx context.Context, processed <-chan struct{}, retransmit func(), interval time.Duration) error {
	var tickC <-chan time.Time
	if retransmit != nil && interval > 0 {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		tickC = ticker.C
	}
	for {
		select {
		case <-processed:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-tickC:
			retransmit()
		}
	}
}

// saveRouteGroupRules builds the group for one dial or accept. role is seeded at creation,
// or the mux widens before it is known.
func (r *router) saveRouteGroupRules(ctx context.Context, rules routing.EdgeRules, nsConf noise.Config, appName, role string, datagram bool) (*NoiseRouteGroup, error) {
	// Check context before starting
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var log *logging.Logger
	if appName != "" {
		log = r.logger.WithAppName(appName)
	} else {
		log = r.scopedLog(rules.Desc.SrcPort())
	}
	log.Debugf("Saving route group rules with desc: %s", &rules.Desc)

	// Groups not yet wrapped with noise stay in rgsRaw, since wrapping needs them for handshake
	// packets.

	r.mx.Lock()

	// first ensure that this rg is not being wrapped with noise right now
	if _, ok := r.rgsRaw[rules.Desc]; ok {
		r.mx.Unlock()
		log.Warnf("Desc %s already reserved, skipping...", &rules.Desc)
		return nil, fmt.Errorf("%w: desc %s", errRouteGroupInitializing, &rules.Desc)
	}

	// we need to close currently existing wrapped rg if there's one
	nrg, ok := r.rgsNs[rules.Desc]

	// Look up the transport for the first hop - fail early if not available
	nextTpID := rules.Forward.NextTransportID()
	tp := r.tm.Transport(nextTpID)
	if tp == nil {
		r.mx.Unlock()
		return nil, fmt.Errorf("transport %s not found locally", nextTpID)
	}

	rgCfg := DefaultRouteGroupConfig()
	rgCfg.FEC = r.muxFEC.Load()
	rg := NewRouteGroup(rgCfg, r.rt, rules.Desc, r.mLogger)
	rg.muxEvents = &r.muxEvents
	rg.rehomeHost = r
	rg.SetAppName(appName)
	// Seed the role before anyone widens the group. It is a no-op when empty.
	rg.SetTunnelRole(role)
	rg.initiator = nsConf.Initiator
	rg.localPK = nsConf.LocalPK
	// Give the group the KK keys for per-frame noise, used if both advertise CapPerFrameNoise,
	// else stream noise.
	rg.nsConf = nsConf
	rg.perFrameNoiseWant = PerFrameNoiseEnabled()
	initiatorWord := "accepted from the setup node"
	if nsConf.Initiator {
		initiatorWord = "dialed by this visor"
	}
	rg.noteMuxEvent(MuxEvent{Event: MuxEventGroupCreated, By: MuxByLocal, LegIndex: -1,
		Reason: "route group " + initiatorWord})
	rg.appendRules(rules.Forward, rules.Reverse, tp, "route setup: primary leg")
	// we put raw rg so it can be accessible to the router when handshake packets come in
	r.rgsRaw[rules.Desc] = rg
	r.mx.Unlock()

	// Deliver frames parked before registration, so a racing handshake completes.
	for _, pp := range r.pending.take(rules.Desc) {
		if err := rg.handlePacket(pp.pkt); err != nil {
			log.WithError(err).Debug("Failed to re-dispatch parked packet after route group registration")
		}
	}

	if nsConf.Initiator {
		if err := rg.sendHandshake(true); err != nil {
			log.WithError(err).Errorf("Failed to send handshake from route group (%s): %v, closing...",
				&rules.Desc, err)
			if err := rg.Close(); err != nil {
				log.WithError(err).Errorf("Failed to close route group (%s): %v", &rules.Desc, err)
			}
			// Clean up rgsRaw on failure to prevent blocking future connections
			r.mx.Lock()
			delete(r.rgsRaw, rules.Desc)
			r.mx.Unlock()

			return nil, fmt.Errorf("sendHandshake (%s): %w", &rules.Desc, err)
		}
	}

	// Use parent context for overall timeout, with handshake-specific timeout as fallback
	hsCtx, hsCancel := context.WithTimeout(ctx, handshakeAwaitTimeout)
	defer hsCancel()

	// Only the initiator retransmits its handshake, since one lost packet would eat the whole
	// timeout.
	var retransmit func()
	if nsConf.Initiator {
		retransmit = func() {
			if err := rg.sendHandshake(true); err != nil {
				log.WithError(err).Debugf("Handshake retransmit failed for %s", &rules.Desc)
			}
		}
	}

	if err := awaitHandshakeAck(hsCtx, rg.handshakeProcessed, retransmit, handshakeRetransmitInterval); err != nil {
		// Check if parent context was canceled (e.g., setup timeout)
		if ctx.Err() != nil {
			log.Debugf("Route group setup canceled for %s: %v", &rules.Desc, ctx.Err())
			// Clean up
			if err := rg.Close(); err != nil {
				log.WithError(err).Warnf("Failed to close route group on context cancellation")
			}
			r.mx.Lock()
			delete(r.rgsRaw, rules.Desc)
			r.mx.Unlock()
			return nil, ctx.Err()
		}
		// Fail loudly, not downgrade, or the app looks running but black-holes. Log rules via
		// Rule.String(), since NextRouteID panics on Consume.
		log.WithField("timeout", handshakeAwaitTimeout).
			WithField("fwd_rule", rules.Forward.String()).
			WithField("rev_rule", rules.Reverse.String()).
			Warn("Remote handshake not received within timeout — failing dial")
		// Clean up rgsRaw + delete the rules we installed locally so the
		// keyRouteIDs are free for the next attempt.
		if err := rg.Close(); err != nil {
			log.WithError(err).Warnf("Failed to close route group on handshake timeout")
		}
		r.mx.Lock()
		delete(r.rgsRaw, rules.Desc)
		r.mx.Unlock()
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
		return nil, fmt.Errorf("remote handshake not received within %s (peer %s likely unreachable, app down, or whitelist-rejected)",
			handshakeAwaitTimeout, rules.Desc.DstPK())
	}

	if !nsConf.Initiator {
		if err := rg.sendHandshake(true); err != nil {
			log.WithError(err).Errorf("Failed to send handshake from route group (%s): %v, closing...",
				&rules.Desc, err)
			if err := rg.Close(); err != nil {
				log.WithError(err).Errorf("Failed to close route group (%s): %v", &rules.Desc, err)
			}
			// Clean up rgsRaw on failure to prevent blocking future connections
			r.mx.Lock()
			delete(r.rgsRaw, rules.Desc)
			r.mx.Unlock()

			return nil, fmt.Errorf("sendHandshake (%s): %w", &rules.Desc, err)
		}

		// The responder is the bulk sender, so give a mux group capacity bulk-spread. SetMuxMode
		// still overrides it.
		if rg.mux != nil && r.ResponderBulkSpread() {
			rg.applyDistribution(DistributionConfig{Mode: DistributionCapacity})
		}
	}

	if ok && nrg != nil {
		// if already functioning wrapped rg exists, we safely close it here
		log.Debugf("Noise route group with desc %s already exists, closing the old one and replacing...", &rules.Desc)

		if err := nrg.Close(); err != nil {
			log.Errorf("Error closing already existing noise route group: %v", err)
		}

		log.Debugf("Successfully closed old noise route group")
	}

	if rg.encrypt && rg.perFrameNoiseActive {
		// With per-frame noise the mux already seals frames, so skip the stream-noise wrap.
		nrg = &NoiseRouteGroup{rg: rg, Conn: rg}
		log.Debugf("Per-frame noise route group ready (%s): EncryptConn bypassed", &rules.Desc)
	} else if rg.encrypt {
		// wrapping rg with noise
		wrappedRG, err := network.EncryptConn(nsConf, rg)
		if err != nil {
			// Log rules via Rule.String(), since type accessors panic on Consume rules. "No data
			// captured" usually means the initiator timed out.
			log.WithError(err).
				WithField("fwd_rule", rules.Forward.String()).
				WithField("rev_rule", rules.Reverse.String()).
				Errorf("Failed to wrap route group (%s): %v, closing...", &rules.Desc, err)
			if err := rg.Close(); err != nil {
				log.WithError(err).Errorf("Failed to close route group (%s): %v", &rules.Desc, err)
			}
			// Clean up rgsRaw on failure to prevent blocking future connections
			r.mx.Lock()
			delete(r.rgsRaw, rules.Desc)
			r.mx.Unlock()

			return nil, fmt.Errorf("WrapConn (%s): %w", &rules.Desc, err)
		}

		nrg = &NoiseRouteGroup{
			rg:   rg,
			Conn: wrappedRG,
		}
	} else {
		nrg = &NoiseRouteGroup{
			rg:   rg,
			Conn: rg,
		}
	}

	r.mx.Lock()
	// put ready nrg and remove raw rg, we won't need it anymore
	r.rgsNs[rules.Desc] = nrg
	delete(r.rgsRaw, rules.Desc)
	closeEarly := rg.closeEarly
	r.mx.Unlock()

	// Drain aux legs buffered while the group was initializing (#80). No-op on the initiator.
	r.drainPendingLegs(nrg, rules.Desc)

	// Build the faithful-UDP sibling from the reliable session's secret (#2607). Best-effort.
	if datagram {
		r.buildDatagramSibling(rules, nsConf, nrg.Conn, tp)
	}

	for _, packet := range closeEarly {
		if err := r.handleClosePacket(ctx, packet); err != nil {
			log.WithError(err).Debug("Failed to handle a close that came during the setup")
		}
	}

	return nrg, nil
}

// acceptEntry is a route setup waiting for AcceptRoutes, with its arrival time.
type acceptEntry struct {
	rules routing.EdgeRules
	at    time.Time
}

// acceptResult is one setup's outcome once its handshake has been waited for.
type acceptResult struct {
	conn net.Conn
	err  error
}
