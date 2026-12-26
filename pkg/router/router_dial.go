// Package router pkg/router/router_dial.go c2-net-routing
// router_dial.go contains route dialing and route finding logic.
package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// wantsDirectTransport reports whether a dial may create a direct transport
// to its destination, which needs at least one direction allowed one hop.
func wantsDirectTransport(baseMinHops uint16, opts *DialOptions) bool {
	return baseMinHops == 1 && (opts.EffectiveMinHops(true) <= 1 || opts.EffectiveMinHops(false) <= 1)
}

// directRouteAllowed reports whether a dial may ride the direct transport in
// both directions, which a per-dial min-hops above 1 rules out.
func directRouteAllowed(baseMinHops uint16, opts *DialOptions) bool {
	return baseMinHops == 1 && !opts.AnyMinHopsConstraint()
}

// DialRoutes dials rPK from lPort to rPort, finding and setting up routes and returning a
// RouteGroup. nil opts means all 1.
func (r *router) DialRoutes(
	ctx context.Context,
	rPK cipher.PubKey,
	lPort, rPort routing.Port,
	opts *DialOptions,
) (net.Conn, error) {

	// Callers like api_skynet.ConnectRawTCP pass nil opts, which the success path dereferences,
	// so normalize it.
	if opts == nil {
		opts = &DialOptions{}
	}

	log := r.scopedLogForOpts(opts, lPort)

	if rPK.Null() {
		err := ErrRemoteEmptyPK
		log.WithError(err).Error("Failed to dial routes.")
		return nil, fmt.Errorf("failed to dial routes: %w", err)
	}

	// An adoption builds no route: the chain already exists (leg_adopt.go).
	if opts.AdoptReservePort != 0 {
		return r.adoptLegReserve(ctx, log, rPK, lPort, rPort, opts)
	}

	// Routing policy hook (RFC #2882) may adjust knobs or refuse the dial. nil costs nothing,
	// and --direct dials skip policy.
	if opts != nil && opts.EnsureDirectTransport {
		log.Debug("--direct dial: bypassing routing policy (policy-free 1-hop direct leg)")
	}
	if hook := r.dialPolicyHook(opts, rPort); hook != nil {
		if opts == nil {
			opts = &DialOptions{}
		}
		appName := ""
		if opts != nil {
			appName = opts.AppName
		}
		info := DialInfo{
			AppName:      appName,
			PeerPK:       rPK,
			LPort:        lPort,
			RPort:        rPort,
			CLIOverrides: buildCLIOverrides(opts),
		}
		if adj, hookErr := hook.BeforeDial(ctx, info); hookErr != nil {
			// A policy error is non-fatal. The hook's failure mode decides whether to drop.
			log.WithError(hookErr).Debug("policy hook errored; proceeding without adjustment")
		} else if err := applyAdjustment(opts, adj); err != nil {
			log.WithField("policy_decision", "drop").Info("Dial refused by routing policy.")
			return nil, err
		} else if adj.MuxRoutes > 0 || adj.MinHops > 0 || adj.Distribution.Mode != DistributionUnset {
			log.
				WithField("policy_mux", adj.MuxRoutes).
				WithField("policy_min_hops", adj.MinHops).
				WithField("policy_distribution", adj.Distribution.Mode).
				Debug("Routing policy adjusted dial opts.")
		}
	}

	if r.conf.MinHops == 0 {
		log.Error("Routing disabled. (minhop=0)")
		return nil, fmt.Errorf("routing disabled. (minhop=0)")
	}

	lPK := r.conf.PubKey
	forwardDesc := routing.NewRouteDescriptor(lPK, rPK, lPort, rPort)

	// Dial the tunnel's legs now if a dial-time tunnel width is set. Off by default.
	if legs := applyDialTunnelLegs(opts); legs > 0 {
		opts.note("dial-time tunnel legs: %d", legs)
		log.WithField("tunnel_legs", legs).Debug("Dialing tunnel with its legs.")
	}

	// Exclude first hops of sibling tunnels to this exit so throughput sums
	// (docs/mux_aggregation_rfc.md step 3). Soft, and a lone dial is untouched.
	if opts.DiversifyTransports {
		// Unfinished dials have no route group yet, so also exclude their claimed first hops
		// (#5125).
		if exIDs, exPeers, exIPs := r.inFlightFirstHopExclusions(rPK, rPort); len(exIDs) > 0 {
			opts.ExcludeTransportIDs = append(opts.ExcludeTransportIDs, exIDs...)
			opts.ExcludeFirstHopPeers = append(opts.ExcludeFirstHopPeers, exPeers...)
			opts.ExcludeFirstHopIPs = append(opts.ExcludeFirstHopIPs, exIPs...)
			opts.note("diversify: %d dial(s) in flight to %s:%d, excluding their claimed first hop(s) %s",
				len(exIDs), rPK.String()[:8], rPort, shortTpIDs(exIDs))
			log.WithField("inflight_dials", len(exIDs)).
				Debug("Diversifying around the first hops in-flight sibling dials have claimed.")
		}
		if exIDs, exPKs, exPeers, exIPs, count := r.siblingRouteGroupExclusions(lPK, rPK, rPort); count > 0 {
			opts.ExcludeTransportIDs = append(opts.ExcludeTransportIDs, exIDs...)
			opts.ExcludeIntermediatePKs = append(opts.ExcludeIntermediatePKs, exPKs...)
			opts.ExcludeFirstHopPeers = append(opts.ExcludeFirstHopPeers, exPeers...)
			opts.ExcludeFirstHopIPs = append(opts.ExcludeFirstHopIPs, exIPs...)
			opts.note("diversify: %d sibling group(s) to %s:%d, excluding first-hop tp(s) %s and %d first-hop peer(s)",
				count, rPK.String()[:8], rPort, shortTpIDs(exIDs), len(exPeers))
			log.WithField("sibling_tunnels", count).
				WithField("exclude_tps", len(exIDs)).
				WithField("exclude_first_hop_peers", len(exPeers)).
				WithField("exclude_intermediates", len(exPKs)).
				Debug("Diversifying multi-tunnel dial over disjoint first-hop transports.")
		} else {
			opts.note("diversify: no sibling group to %s:%d yet", rPK.String()[:8], rPort)
		}
	}

	// baseMinHops is local. Never write r.conf.MinHops, since dials run concurrently and error
	// returns would leave it stuck at 1.
	baseMinHops := r.conf.MinHops
	// --direct creates a direct transport if none is open, using the preference order with dmsg
	// last. Any min-hops constraint suppresses the downgrade.
	if opts != nil && opts.EnsureDirectTransport && !r.isTpdExist(rPK) {
		if err := r.tm.EnsureBestTransport(ctx, rPK); err != nil {
			log.WithError(err).WithField("remote", rPK).
				Debug("--direct: could not create a direct transport on demand")
		}
	}
	// Downgrade only if nothing asks for more than one hop, including the global setting, or
	// the VPN privacy control is silently ignored.
	if r.isTpdExist(rPK) && r.EffectiveMinHops(opts) <= 1 {
		baseMinHops = 1
	}

	// Check if existing transport only mode is set on the router
	routerExistingTpOnly := r.existingTpOnly.Load()

	// Only run route setup hooks (which may create new transports) if UseExistingTpOnly is false
	// on both the router level and the dial options level
	useExistingOnly := routerExistingTpOnly || (opts != nil && opts.UseExistingTpOnly)
	// hookDone signals a background transport-creation hook finished.
	var hookDone chan struct{}
	if wantsDirectTransport(baseMinHops, opts) && !useExistingOnly {
		r.routeSetupHookMu.Lock()
		hooks := r.routeSetupHooks
		r.routeSetupHookMu.Unlock()
		if len(hooks) != 0 {
			if r.conf.DisableRaceRouteSetup {
				// Legacy synchronous path: create the transport, THEN route.
				for _, rsf := range hooks {
					if err := rsf(rPK, r.tm); err != nil {
						return nil, err
					}
				}
			} else {
				// The hook can block ~20s, so run it in the background and route over existing transports.
				// It is not canceled when this dial returns.
				hookDone = make(chan struct{})
				go func() {
					defer close(hookDone)
					for _, rsf := range hooks {
						if err := rsf(rPK, r.tm); err != nil {
							log.WithError(err).Debug("background route-setup hook (transport creation) failed; relying on existing routes")
						}
					}
				}()
			}
		}
	} else if useExistingOnly {
		log.Debug("UseExistingTpOnly is set, skipping transport creation hooks")
	}

	// Retry with fresh routes, since finder results can be stale. Local routing is
	// deterministic, so fail fast there.
	forceLocal := r.forceLocalRoutes.Load()
	// maxRetries bounds the candidate routes tried. Each failure excludes an intermediate and
	// re-fetches.
	const maxRetries = 6
	maxFetchAttempts := maxRetries
	if forceLocal {
		maxFetchAttempts = 1
	}

	// With zero transports and no background hook, the finder cannot return anything, so fail
	// fast. With a hook pending, wait.
	if hookDone == nil && r.tm != nil && r.tm.TransportCount() == 0 {
		log.Debug("No local transports and no pending transport creation; skipping route finder")
		// Name min-hops when it explains the lack of transports. The on-demand hook runs only at
		// baseMinHops 1.
		if baseMinHops > 1 {
			// Mention public autoconnect, since it provides the intermediates multihop needs. One
			// 1-hop dial would not.
			return nil, fmt.Errorf("no transports available and none created for a multi-hop dial "+
				"(min_hops=%d): this visor holds no transport to route through — "+
				"enable autoconnect to public visors so it builds some, or lower the setting",
				baseMinHops)
		}
		return nil, fmt.Errorf("no transports available; route setup skipped")
	}

	// Set after a cascade route fails its handshake, so later attempts use the setup-node path
	// (WithForceLegacyRouteSetup).
	escalateToLegacy := false

	// First hops claimed against sibling dials until this returns, by when the group is
	// registered (dial_first_hop_holds.go, #5125).
	var claimReleases []func()
	claimLosses := 0
	defer func() {
		for _, release := range claimReleases {
			release()
		}
	}()

	for attempt := 1; attempt <= maxRetries; attempt++ {
		// Race setup of the top-K candidates, first handshake wins. Not on cold start, local mode
		// or route-selecting policy. Total failure falls through to sequential.
		if K := r.effectiveParallelK(opts); K > 1 && hookDone == nil && !forceLocal && !r.hasRouteSelectingHook() {
			keepAlive := DefaultRouteKeepAlive
			if opts != nil && opts.KeepAlive > 0 {
				keepAlive = opts.KeepAlive
			}
			candidates, ferr := r.fetchCandidateRoutes(ctx, log, lPK, rPK, opts, baseMinHops, keepAlive, forwardDesc, K)
			if ferr == nil && len(candidates) >= 2 {
				nsConf := noise.Config{
					LocalPK:   r.conf.PubKey,
					LocalSK:   r.conf.SecKey,
					RemotePK:  rPK,
					Initiator: true,
				}
				appName := ""
				datagram := false
				role := ""
				if opts != nil {
					appName = opts.AppName
					datagram = opts.Datagram
					role = opts.TunnelRole
				}
				dial := func(dctx context.Context, c routing.BidirectionalRoute) (routing.EdgeRules, cipher.PubKey, error) {
					return r.dialRouteGroup(dctx, log, c)
				}
				handshake := func(hctx context.Context, _ routing.BidirectionalRoute, rules routing.EdgeRules) (*NoiseRouteGroup, error) {
					if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
						return nil, err
					}
					nrg, err := r.saveRouteGroupRules(hctx, rules, nsConf, appName, role, datagram)
					if err != nil {
						// Free the local key route IDs so the next candidate /
						// attempt can reserve cleanly (mirrors the sequential path).
						r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
						return nil, err
					}
					return nrg, nil
				}
				onLoser := func(c routing.BidirectionalRoute) {
					// Mark failed candidates' intermediates suspect, for every failure mode (#4063).
					r.suspects.armAll(intermediatePKsOfPath(c.Forward, lPK, rPK))
				}
				// Claim all raced first hops and drop any a sibling dial holds (#5125). Released when the
				// race ends.
				var raceReleases []func()
				releaseRaced := func() {
					for _, release := range raceReleases {
						release()
					}
					raceReleases = nil
				}
				if opts != nil && opts.DiversifyTransports {
					free := make([]routing.BidirectionalRoute, 0, len(candidates))
					for _, c := range candidates {
						release, claimed := r.claimFirstHop(rPK, rPort, c.Forward)
						if !claimed {
							continue
						}
						raceReleases = append(raceReleases, release)
						free = append(free, c)
					}
					if len(free) == 0 {
						opts.note("K-race: every candidate's first hop is claimed by an in-flight sibling dial; sequential dial")
						log.Debug("diversify: in-flight sibling dials hold every raced candidate's first hop; deferring to the sequential dial")
					}
					candidates = free
				}
				// Empty means all were claimed by others. The sequential path below re-picks.
				if len(candidates) > 0 {
					nrg, rules, winIdx, rerr := r.raceCandidateSetup(ctx, log, candidates, dial, handshake, onLoser)
					releaseRaced()
					if rerr == nil {
						opts.note("K-race: candidate %d/%d won", winIdx+1, len(candidates))
						return r.finishDial(log, nrg, rules, candidates[winIdx].Forward, candidates[winIdx].Reverse, forwardDesc, opts, rPK, lPort, rPort), nil
					}
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					// All raced candidates failed. Exclude their intermediates and fall through to sequential.
					for _, c := range candidates {
						for _, ipk := range intermediatePKsOfPath(c.Forward, lPK, rPK) {
							opts = appendExcludeIntermediate(opts, ipk)
						}
					}
					log.WithError(rerr).Warnf("Parallel route setup: all %d candidate(s) failed (attempt %d/%d); excluding intermediates, falling back to sequential setup",
						len(candidates), attempt, maxRetries)
				}
			}
			// ferr != nil or <2 candidates: fall through to the sequential path,
			// which has the full retry/local-calc machinery.
		}

		var forwardPath, reversePath []routing.Hop
		var err error
		if hookDone != nil {
			// At cold start the finder can block ~10s and only return multihop, so race it against the
			// new direct transport. Consumed once.
			fetchCtx, cancelFetch := context.WithCancel(ctx)
			type fetchRes struct {
				fwd, rev []routing.Hop
				err      error
			}
			resCh := make(chan fetchRes, 1)
			// The fetch may be abandoned while it still writes to its options.
			fetchOpts := *opts
			fetchOpts.dialNotes = nil
			go func() {
				f, rv, e := r.fetchBestRoutes(fetchCtx, log, lPK, rPK, &fetchOpts, baseMinHops)
				resCh <- fetchRes{f, rv, e}
			}()
			adopt := func(res fetchRes) {
				forwardPath, reversePath, err = res.fwd, res.rev, res.err
				opts.Distribution = fetchOpts.Distribution
				opts.dialNotes = append(opts.dialNotes, fetchOpts.dialNotes...)
			}
			select {
			case <-hookDone:
				hookDone = nil // consume the race signal once
				// A diversify dial's direct route must not reuse a sibling's transport, so filter it.
				f, rv, ok := r.directRoute(lPK, rPK)
				ok = ok && directRouteAllowed(baseMinHops, opts)
				if ok && opts.DiversifyTransports && r.firstHopExcluded(f, opts) {
					// Direct transports to the same exit twin the sibling's, so take one only if truly free,
					// else wait for intermediates.
					if free := r.freeFirstHops(r.directRoutes(lPK, rPK), opts); len(free) > 0 {
						f = r.rankFreeFirstHops(ctx, opts, free, nil)[0]
						rv = reverseHops(f)
					} else {
						opts.note("hook-race: every direct route to %s shares the sibling's first hop (%s); awaiting the ranked candidates",
							rPK.String()[:8], f[0].TpID.String()[:8])
						ok = false
					}
				}
				if ok {
					cancelFetch() // direct transport up → abandon the finder query
					log.Debug("Direct transport ready; using 1-hop route (route-finder query abandoned)")
					if opts.DiversifyTransports {
						opts.note("hook-race: direct route %s", f[0].TpID.String()[:8])
					}
					forwardPath, reversePath, err = f, rv, nil
				} else {
					// Hook finished but no direct transport (dst not directly
					// reachable) — we genuinely need the finder's multihop route.
					adopt(<-resCh)
				}
			case res := <-resCh:
				// Finder (or a route over existing transports) returned first.
				adopt(res)
			case <-ctx.Done():
				cancelFetch()
				return nil, ctx.Err()
			}
			cancelFetch()
		} else {
			forwardPath, reversePath, err = r.fetchBestRoutes(ctx, log, lPK, rPK, opts, baseMinHops)
		}
		if errors.Is(err, ErrNoDisjointFirstHop) {
			// Settled, not transient, so surface it at once for the caller to stop growing its pool.
			return nil, err
		}
		if err != nil {
			// Cold peer: wait once for the background hook's direct transport, bounded by the dial ctx.
			if hookDone != nil {
				log.Debug("No route over existing transports; waiting for background transport creation")
				select {
				case <-hookDone:
					hookDone = nil // wait at most once
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if attempt < maxFetchAttempts {
				log.WithError(err).Warnf("Route finder failed (attempt %d/%d), retrying with fresh query...", attempt, maxRetries)
				continue
			}
			if forceLocal {
				return nil, fmt.Errorf("local route calc: %w", err)
			}
			return nil, fmt.Errorf("route finder: %w", err)
		}

		// Last RequireDisjointFirstHop gate, covering routes from the races and local calc.
		if opts != nil && opts.DiversifyTransports && opts.RequireDisjointFirstHop && r.firstHopExcluded(forwardPath, opts) {
			opts.note("required disjoint first hop: picked route shares %s; settling", forwardPath[0].TpID.String()[:8])
			return nil, noDisjointFirstHopErr(rPK, 1)
		}

		// Claim the first hop before setup, since a concurrent sibling saw the same snapshot and
		// only one may win (#5125).
		if opts != nil && opts.DiversifyTransports && len(forwardPath) > 0 {
			release, claimed := r.claimFirstHop(rPK, rPort, forwardPath)
			if !claimed {
				claimLosses++
				opts.note("first hop %s is claimed by an in-flight sibling dial; re-picking", forwardPath[0].TpID.String()[:8])
				r.excludeHeldFirstHops(lPK, rPK, rPort, forwardPath, opts)
				// A lost claim says nothing about the topology, so it does not
				// spend a fetch attempt and never reports the pool as settled.
				if claimLosses <= maxFirstHopClaimLosses {
					attempt--
					continue
				}
				if opts.RequireDisjointFirstHop {
					return nil, errFirstHopClaimContention
				}
			} else {
				claimReleases = append(claimReleases, release)
			}
		}

		keepAlive := DefaultRouteKeepAlive
		if opts != nil && opts.KeepAlive > 0 {
			keepAlive = opts.KeepAlive
		}
		req := routing.BidirectionalRoute{
			Desc:      forwardDesc,
			KeepAlive: keepAlive,
			Forward:   forwardPath,
			Reverse:   reversePath,
		}

		// Bound this attempt so an RPC that never replies cannot wedge the dial
		// (see setupAttemptTimeout).
		setupCtx := ctx
		if escalateToLegacy {
			setupCtx = WithForceLegacyRouteSetup(ctx)
		}
		dialCtx, cancelDial := context.WithTimeout(setupCtx, setupAttemptTimeout(ctx))
		rules, connectedNode, err := r.dialRouteGroup(dialCtx, log, req)
		cancelDial()
		if err != nil {
			// Stop retrying once the parent dial deadline is done, so the app's --reconnect can restart.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Exclude only the intermediate the DialError names, not the whole path, to keep healthy
			// candidates (#2750 breaker also counts it).
			if failedPK, ok := extractFailedIntermediatePK(err, lPK, rPK); ok {
				opts = appendExcludeIntermediate(opts, failedPK)
				log.WithError(err).Warnf("Route setup failed on intermediate %s (attempt %d/%d); excluding from next route-finder pick",
					failedPK, attempt, maxRetries)
			}
			if attempt < maxRetries {
				log.WithError(err).Warnf("Route setup failed (attempt %d/%d), retrying with fresh route...", attempt, maxRetries)
				continue
			}
			log.WithError(err).Error("Error dialing route group")
			return nil, err
		}

		// Reorder setup nodes to prioritize the one that worked
		if !connectedNode.Null() {
			r.setupNodePromote(connectedNode)
		}

		if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
			if attempt < maxRetries {
				log.WithError(err).Warnf("Saving routing rules failed (attempt %d/%d), retrying with fresh route...", attempt, maxRetries)
				continue
			}
			log.WithError(err).Error("Error saving routing rules")
			return nil, err
		}

		nsConf := noise.Config{
			LocalPK:   r.conf.PubKey,
			LocalSK:   r.conf.SecKey,
			RemotePK:  rPK,
			Initiator: true,
		}

		appName := ""
		datagram := false
		role := ""
		if opts != nil {
			appName = opts.AppName
			datagram = opts.Datagram
			role = opts.TunnelRole
		}
		hsStart := time.Now()
		nrg, err := r.saveRouteGroupRules(ctx, rules, nsConf, appName, role, datagram)
		if err != nil {
			// Remember the dead route itself, since opts exclusions die with this dial
			// (dead_route_cache.go).
			r.deadRoutes.mark(forwardPath, time.Since(hsStart), time.Now())
			// Clean up saved rules on failure
			r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
			// Check if context was canceled
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Setup succeeded but the handshake failed, so an intermediate is not forwarding. Exclude
			// this route's hops and retry. Direct routes fail fast.
			deadInter := intermediatePKsOfPath(forwardPath, lPK, rPK)
			// A failed handshake may mean the destination rejects cascade setup, so escalate to the
			// setup-node path, even for direct routes.
			firstLegacyEscalation := false
			if !escalateToLegacy {
				escalateToLegacy = true
				firstLegacyEscalation = true
				log.WithError(err).Warnf("Route data-plane handshake failed (attempt %d/%d); escalating remaining attempts to the classic setup-node path",
					attempt, maxRetries)
			}
			for _, ipk := range deadInter {
				opts = appendExcludeIntermediate(opts, ipk)
			}
			if (len(deadInter) > 0 || errors.Is(err, ErrNoSuitableTransport) || firstLegacyEscalation) && attempt < maxRetries {
				log.WithError(err).Warnf("Route setup failed at handshake/data plane (attempt %d/%d); excluding %d intermediate(s) and retrying with a fresh route",
					attempt, maxRetries, len(deadInter))
				continue
			}
			return nil, fmt.Errorf("saveRouteGroupRules: %w", err)
		}

		// The route group is up: this is the working base. Wire mux
		// growth / self-heal / hooks on top and return.
		return r.finishDial(log, nrg, rules, forwardPath, reversePath, forwardDesc, opts, rPK, lPort, rPort), nil
	}

	// Should never reach here, but handle it gracefully
	return nil, fmt.Errorf("failed to establish route after %d attempts", maxRetries)
}

// finishDial wires loops, background mux legs, distribution and hooks onto a new group.
// Sequential and race setup share it.
func (r *router) finishDial(
	log *logging.Logger,
	nrg *NoiseRouteGroup,
	rules routing.EdgeRules,
	forwardPath, reversePath []routing.Hop,
	forwardDesc routing.RouteDescriptor,
	opts *DialOptions,
	rPK cipher.PubKey,
	lPort, rPort routing.Port,
) net.Conn {
	// Store the complete forward route hops for later retrieval
	nrg.SetForwardHops(forwardPath)
	// A multi-tunnel app labels its own tunnels (active / standby) at dial
	// time; every other dial leaves this empty.
	if opts != nil {
		nrg.rg.SetTunnelRole(opts.TunnelRole)
	}
	// A diversify dial leaves its decision trail on the group (see DialOptions.note).
	if opts != nil && len(opts.dialNotes) > 0 {
		first := "none"
		if len(forwardPath) > 0 {
			first = forwardPath[0].TpID.String()[:8]
		}
		nrg.rg.noteMuxEvent(MuxEvent{Event: MuxEventDialDecision, By: MuxByLocal, LegIndex: 0,
			Reason: strings.Join(opts.dialNotes, "; ") + "; first hop " + first})
	}
	// Record the primary's far-end transport (reversePath[0].TpID) so later aux legs avoid it.
	nrg.rg.recordLegRoute(forwardPath, reversePath)

	// A route dying without carrying a byte counts as dead too, and payload clears it
	// (dead_route_cache.go).
	if r.deadRoutes != nil && len(forwardPath) > 0 {
		route := append([]routing.Hop(nil), forwardPath...)
		nrg.rg.SetCloseObserver(func(age time.Duration, carried uint64) {
			if carried > 0 {
				r.deadRoutes.clear(route)
				return
			}
			r.deadRoutes.mark(route, age, time.Now())
		})
	}

	nrg.rg.startOffServiceLoops()

	log.Debugf("Created new routes to %s on port %d", rPK, lPort)

	// Wire on_leg_change (RFC #2882 phase 6) before spawning async legs so they fire it.
	if lch, ok := r.effectiveDialHook(rPort).(LegChangeHook); ok && lch != nil {
		nrg.rg.SetLegChangeHook(lch, DialInfo{
			AppName: opts.AppName,
			PeerPK:  rPK,
			LPort:   lPort,
			RPort:   rPort,
		})
	}

	// Add-leg callback closing over the dial shape, used by self-heal and rotation (RFC #2882).
	muxTarget := 1
	if opts != nil {
		if eff := opts.EffectiveMuxRoutes(true); eff > muxTarget {
			muxTarget = eff
		}
		if eff := opts.EffectiveMuxRoutes(false); eff > muxTarget {
			muxTarget = eff
		}
	}
	// A same-LAN destination is best on its one direct link. Aux legs would add remote hops.
	if muxTarget > 1 && r.isSameLANDest(forwardDesc.DstPK()) {
		r.logger.WithField("dst", forwardDesc.DstPK().String()).
			Debug("same-LAN destination: forcing direct (no warm-standby mux)")
		muxTarget = 1
	}
	// No mux for control ports or standby tunnels, which get one leg from birth. policyTarget
	// keeps the width for a later promotion.
	policyTarget := muxTarget
	if clamped := nrg.rg.dialMuxTarget(muxTarget); clamped != muxTarget {
		r.logger.WithField("dst", forwardDesc.DstPK().String()).
			WithField("tunnel_role", nrg.rg.TunnelRole()).
			Debug("standby tunnel: single leg whatever the mux width says")
		muxTarget = clamped
	}
	if policyTarget > 1 && isControlPlanePort(rPort) {
		r.logger.WithField("dst", forwardDesc.DstPK().String()).
			WithField("port", rPort).
			Debug("control-plane destination port: forcing direct (no warm-standby mux)")
		muxTarget = 1
		policyTarget = 1
	}
	if policyTarget > 1 {
		// Copy into locals so the goroutine does not race the dial return.
		optsCopy := *opts
		fwdDescCopy := forwardDesc
		nrgCapture := nrg
		primaryTpID := rules.Forward.NextTransportID()
		wire := r.muxPolicyWiring(nrgCapture, &optsCopy, fwdDescCopy, rPort)
		if muxTarget <= 1 {
			// A pooled standby holds one leg. If the shape promotes it, it
			// becomes a tunnel the policy governs and needs the same wiring.
			nrg.rg.setPromoteWiring(func() { wire(policyTarget) })
			nrg.rg.applyDistribution(opts.Distribution)
			return nrg
		}
		wire(muxTarget)

		// Set up mux legs in the background since the finder can block. Use a fresh context, as the
		// dial ctx may be canceled on return.
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()

			r.establishMuxRoutes(bgCtx, nrgCapture, &optsCopy, fwdDescCopy, primaryTpID)

			// Apply distribution after establishMuxRoutes so the selector sees every leg.
			nrgCapture.rg.applyDistribution(optsCopy.Distribution)

			// Heal any initial shortfall, after the callbacks are wired.
			nrgCapture.rg.maybeSelfHeal()
		}()
	} else {
		// No mux: establishMuxRoutes would be a no-op (maxCount <= 1), so
		// just apply the per-dial distribution policy synchronously.
		nrg.rg.applyDistribution(opts.Distribution)
	}

	// NOTE: no MinHops restore needed — baseMinHops is a local var now,
	// r.conf.MinHops is never mutated by the dial path.

	return nrg
}

// muxPolicyWiring returns the function wiring self-heal and policy tick at a width. They
// share one add-leg callback to keep the dial shape.
func (r *router) muxPolicyWiring(nrg *NoiseRouteGroup, opts *DialOptions, fwdDesc routing.RouteDescriptor, rPort routing.Port) func(target int) {
	excludePKsOf := func(excludeHops []string) []cipher.PubKey {
		pks := make([]cipher.PubKey, 0, len(excludeHops))
		for _, h := range excludeHops {
			var pk cipher.PubKey
			if err := pk.Set(h); err == nil {
				pks = append(pks, pk)
			}
		}
		return pks
	}
	applyAdd := func(excludeHops []string) {
		addCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := r.addOneAuxForwardLeg(addCtx, nrg, opts, fwdDesc, excludePKsOf(excludeHops)); err != nil {
			r.logger.WithError(err).Debug("Mux add-leg failed; route group keeps current leg set")
		}
	}
	// The forward-only add-leg serves the adaptive preset's AddForwardLeg: extra
	// upstream capacity without enlarging the download set.
	applyAddForward := func(excludeHops []string) {
		addCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := r.addOneAuxSendLeg(addCtx, nrg, opts, fwdDesc, excludePKsOf(excludeHops)); err != nil {
			r.logger.WithError(err).Debug("Mux forward add-leg failed; route group keeps current leg set")
		}
	}
	return func(target int) {
		nrg.rg.SetSelfHeal(applyAdd, target)
		if rh, ok := r.effectiveDialHook(rPort).(RotationHook); ok && rh != nil && opts.RotationIntervalSeconds > 0 {
			nrg.rg.SetRotation(rh, applyAdd, applyAddForward, time.Duration(opts.RotationIntervalSeconds)*time.Second)
		}
	}
}

// setupPingRoute sets up a ping route with the given forward and reverse paths.
// This is the common setup logic used by PingRoute for both calculated and direct transport routes.
func (r *router) setupPingRoute(
	ctx context.Context,
	forwardDesc routing.RouteDescriptor,
	forwardPath, reversePath []routing.Hop,
	rPK cipher.PubKey,
	opts *DialOptions,
) (net.Conn, error) {
	log := r.scopedLog(forwardDesc.SrcPort())
	keepAlive := DefaultRouteKeepAlive
	if opts != nil && opts.KeepAlive > 0 {
		keepAlive = opts.KeepAlive
	}
	req := routing.BidirectionalRoute{
		Desc:      forwardDesc,
		KeepAlive: keepAlive,
		Forward:   forwardPath,
		Reverse:   reversePath,
	}

	// Debug: log route details before sending to setup node
	log.Debugf("setupPingRoute: Desc.SrcPK=%s, Desc.DstPK=%s", forwardDesc.SrcPK(), forwardDesc.DstPK())
	// Log all forward hops with their transport IDs
	for i, hop := range forwardPath {
		log.Debugf("setupPingRoute: Forward[%d] TpID=%s From=%s To=%s", i, hop.TpID, hop.From, hop.To)
	}
	// Log all reverse hops with their transport IDs
	for i, hop := range reversePath {
		log.Debugf("setupPingRoute: Reverse[%d] TpID=%s From=%s To=%s", i, hop.TpID, hop.From, hop.To)
	}

	rules, connectedNode, err := r.dialRouteGroup(ctx, log, req)
	if err != nil {
		log.WithError(err).Error("Error dialing ping route group")
		return nil, err
	}

	// Reorder setup nodes to prioritize the one that worked
	if !connectedNode.Null() {
		r.setupNodePromote(connectedNode)
	}

	if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
		log.WithError(err).Error("Error saving ping routing rules")
		return nil, err
	}

	nsConf := noise.Config{
		LocalPK:   r.conf.PubKey,
		LocalSK:   r.conf.SecKey,
		RemotePK:  rPK,
		Initiator: true,
	}

	appName := ""
	datagram := false
	role := ""
	if opts != nil {
		appName = opts.AppName
		datagram = opts.Datagram
		role = opts.TunnelRole
	}
	nrg, err := r.saveRouteGroupRules(ctx, rules, nsConf, appName, role, datagram)
	if err != nil {
		// Clean up saved rules if route group setup fails
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
		return nil, fmt.Errorf("saveRouteGroupRules: %w", err)
	}

	// Store the complete forward route hops for later retrieval
	nrg.SetForwardHops(forwardPath)

	nrg.rg.startOffServiceLoops()

	lPort := forwardDesc.SrcPort()
	log.Debugf("Created new ping route to %s on port %d", rPK, lPort)

	return nrg, nil
}

// PingRoute dials rPK for a ping route like DialRoutes but without transport hooks.
// opts.TransportID skips route calculation.
func (r *router) PingRoute(
	ctx context.Context,
	rPK cipher.PubKey,
	lPort, rPort routing.Port,
	opts *DialOptions,
) (net.Conn, error) {

	log := r.scopedLog(lPort)

	if rPK.Null() {
		err := ErrRemoteEmptyPK
		log.WithError(err).Error("Failed to dial ping route.")
		return nil, fmt.Errorf("failed to dial ping route: %w", err)
	}

	if opts == nil {
		opts = DefaultDialOptions()
	}

	lPK := r.conf.PubKey
	forwardDesc := routing.NewRouteDescriptor(lPK, rPK, lPort, rPort)

	// Apply routing policy to pings too, since operators test mux with them. setupPingRoute
	// handles distribution.
	if hook := r.effectiveDialHook(rPort); hook != nil {
		appName := ""
		if opts != nil {
			appName = opts.AppName
		}
		info := DialInfo{
			AppName:      appName,
			PeerPK:       rPK,
			LPort:        lPort,
			RPort:        rPort,
			CLIOverrides: buildCLIOverrides(opts),
		}
		if adj, hookErr := hook.BeforeDial(ctx, info); hookErr != nil {
			log.WithError(hookErr).Debug("policy hook errored on PingRoute; proceeding without adjustment")
		} else if err := applyAdjustment(opts, adj); err != nil {
			log.WithField("policy_decision", "drop").Info("PingRoute refused by routing policy.")
			return nil, err
		} else if adj.MuxRoutes > 0 || adj.MinHops > 0 || adj.Distribution.Mode != DistributionUnset {
			log.
				WithField("policy_mux", adj.MuxRoutes).
				WithField("policy_min_hops", adj.MinHops).
				WithField("policy_distribution", adj.Distribution.Mode).
				Debug("Routing policy adjusted PingRoute opts.")
		}
	}

	// Debug: log what options we received
	log.Debugf("PingRoute opts: TransportID=%s, ForwardHops=%d, ReverseHops=%d", opts.TransportID, len(opts.ForwardHops), len(opts.ReverseHops))

	// If full route is specified, use it directly without route calculation
	if len(opts.ForwardHops) > 0 && len(opts.ReverseHops) > 0 {
		log.Debugf("Using specified %d-hop route to %s", len(opts.ForwardHops), rPK)
		r.lastRouteCalcTime.Store(int64(0)) // No calculation needed
		return r.setupPingRoute(ctx, forwardDesc, opts.ForwardHops, opts.ReverseHops, rPK, opts)
	}

	// If TransportID is specified, use it directly without route calculation (single hop)
	if opts.TransportID != (uuid.UUID{}) {
		log.Debugf("Using specified transport %s for direct route to %s", opts.TransportID, rPK)
		forwardPath := []routing.Hop{{TpID: opts.TransportID, From: lPK, To: rPK}}
		reversePath := []routing.Hop{{TpID: opts.TransportID, From: rPK, To: lPK}}
		r.lastRouteCalcTime.Store(int64(0)) // No calculation needed
		return r.setupPingRoute(ctx, forwardDesc, forwardPath, reversePath, rPK, opts)
	}

	// Local routing is deterministic, so fail fast instead of retrying.
	pingForceLocal := r.forceLocalRoutes.Load()
	// Like DialRoutes, try up to 6 intermediates so one that will not forward does not fail it.
	const maxRetries = 6
	pingMaxFetch := maxRetries
	if pingForceLocal {
		pingMaxFetch = 1
	}
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		// PingRoute has no direct-tp downgrade; use the visor-global base.
		forwardPath, reversePath, err := r.fetchBestRoutes(ctx, log, lPK, rPK, opts, r.conf.MinHops)
		if err != nil {
			if pingForceLocal {
				lastErr = fmt.Errorf("local route calc: %w", err)
			} else {
				lastErr = fmt.Errorf("route finder: %w", err)
			}
			if attempt < pingMaxFetch {
				log.WithError(err).Warnf("Ping route finder failed (attempt %d/%d), retrying...", attempt, maxRetries)
				continue
			}
			return nil, lastErr
		}

		conn, err := r.setupPingRoute(ctx, forwardDesc, forwardPath, reversePath, rPK, opts)
		if err != nil {
			lastErr = err
			// Exclude the failed intermediate and retry, as in DialRoutes (#2750).
			if failedPK, ok := extractFailedIntermediatePK(err, lPK, rPK); ok {
				opts = appendExcludeIntermediate(opts, failedPK)
				log.WithError(err).Warnf("Ping route setup failed on intermediate %s (attempt %d/%d); excluding from next route-finder pick",
					failedPK, attempt, maxRetries)
			} else {
				// A handshake failure does not name the bad hop, so exclude all the route's intermediates.
				for _, ipk := range intermediatePKsOfPath(forwardPath, lPK, rPK) {
					opts = appendExcludeIntermediate(opts, ipk)
				}
			}
			if attempt < maxRetries {
				log.WithError(err).Warnf("Ping route setup failed (attempt %d/%d), retrying...", attempt, maxRetries)
				continue
			}
			return nil, lastErr
		}

		return conn, nil
	}

	return nil, fmt.Errorf("failed to establish ping route after %d attempts: %w", maxRetries, lastErr)
}

// noRouteErr wraps ErrNoRouteFound naming the min-hops that could not be met, since that is
// the setting the user can change.
func noRouteErr(fwdMinHops, revMinHops uint16, dst cipher.PubKey) error {
	minHops := max(revMinHops, fwdMinHops)
	if minHops <= 1 {
		return ErrNoRouteFound
	}
	// Hops are transports, so the intermediates are one fewer.
	intermediates := minHops - 1
	plural := "s"
	if intermediates == 1 {
		plural = ""
	}
	return fmt.Errorf("%w: none to %s with at least %d hop%s (min_hops=%d, %d intermediate%s) — "+
		"lower min_hops or wait for a route through more visors",
		ErrNoRouteFound, dst, minHops, plural, minHops, intermediates, plural)
}

// ErrNoDisjointFirstHop means every route's first hop is held by a sibling group. It is
// settled, so never retry, or setup nodes get stormed (#4325).
var ErrNoDisjointFirstHop = errors.New("no disjoint first-hop route is free")

// noDisjointFirstHopErr wraps ErrNoDisjointFirstHop with the destination and candidate
// count. errors.Is still matches.
func noDisjointFirstHopErr(dst cipher.PubKey, considered int) error {
	return fmt.Errorf("%w: all %d candidate route(s) to %s leave over a first hop a sibling route group already holds",
		ErrNoDisjointFirstHop, considered, dst)
}

// Carrier classes for diversify ranking, best first, outranking latency since sudph carries
// little. Ordering only. swtr and swsr count as direct.
const (
	carrierClassDirect = 0 // stcpr / squicr / stcp / swtr / swsr: a resolved TCP or QUIC link this visor dials
	carrierClassHole   = 1 // sudph: UDP hole-punched through both NATs
	carrierClassP2P    = 2 // webrtc: DTLS+SCTP over ICE, browser-reachable
	carrierClassOther  = 3 // dmsg (relayed), and anything unknown
)

// baseRouteCandidates is the minimum routes requested, and muxRouteHeadroom the extra over
// mux degree so disjoint picks can reach it.
const (
	baseRouteCandidates = 3
	muxRouteHeadroom    = 2
)

// controlPlanePorts are reserved control/telemetry ports whose groups never grow a mux.
// App data ports are absent so they keep it.
var controlPlanePorts = map[uint16]struct{}{
	skyenv.DmsgCtrlPort:                  {}, // 7
	skyenv.DmsgPingPort:                  {}, // 8
	skyenv.DmsgPtyPort:                   {}, // 22 — the observed 32-leg-mux victim
	skyenv.DmsgSetupPort:                 {}, // 36
	skyenv.DmsgHypervisorPort:            {}, // 46
	skyenv.DmsgTransportSetupPort:        {}, // 47
	skyenv.DmsgTransportSetupServicePort: {}, // 48
	skyenv.DmsgGRPCPort:                  {}, // 49
	skyenv.DmsgVisorRPCPort:              {}, // 65
	skyenv.DmsgTransportQueryPort:        {}, // 68
	skyenv.DmsgDHTPort:                   {}, // 100
	skyenv.DmsgAwaitSetupPort:            {}, // 136
}

// isControlPlanePort reports whether p is a control port, whose groups stay single-route
// (controlPlanePorts).
func isControlPlanePort(p routing.Port) bool {
	_, ok := controlPlanePorts[uint16(p)]
	return ok
}

// effectiveDialHook returns the DialHook for rPort, nil for control ports whose handshakes
// it destabilizes, unless Config.PolicyOnControlPorts.
func (r *router) effectiveDialHook(rPort routing.Port) DialHook {
	if r.conf.DialHook == nil {
		return nil
	}
	if isControlPlanePort(rPort) && !r.conf.PolicyOnControlPorts {
		return nil
	}
	return r.conf.DialHook
}

// dialPolicyHook is effectiveDialHook but nil for --direct dials, so the global policy
// cannot re-impose a mux on them.
func (r *router) dialPolicyHook(opts *DialOptions, rPort routing.Port) DialHook {
	if opts != nil && opts.EnsureDirectTransport {
		return nil
	}
	return r.effectiveDialHook(rPort)
}

// setupAttemptTimeout gives an attempt half the remaining time, between
// routeSetupAttemptFloor and routeSetupDialTimeout, so a hung setup leaves retries.
func setupAttemptTimeout(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return routeSetupDialTimeout
	}
	remaining := time.Until(deadline)
	t := min(min(max(remaining/2, routeSetupAttemptFloor), remaining), routeSetupDialTimeout)
	return t
}
