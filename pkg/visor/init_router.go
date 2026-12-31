// Package visor pkg/visor/init_router.go c3-vis-core
// init_router.go contains router initialization logic.
package visor

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/ccding/go-stun/stun"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/policy"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorcore"
)

// getRouteSetupHooks aka autotransport
// nolint: gocyclo
//
//gocyclo:ignore
func getRouteSetupHooks(ctx context.Context, v *Visor, log *logging.Logger) []router.RouteSetupHook {
	retrier := netutil.NewRetrier(log, time.Second, time.Second*20, 3, 1.3)
	return []router.RouteSetupHook{
		func(rPK cipher.PubKey, tm *transport.Manager) error {
			// Any established transport to the peer carries a 1-hop route. Filtering by type made the
			// router dial a new stcpr that could fail.
			establishedTransports, _ := v.Transports(nil, []cipher.PubKey{v.conf.PK}, false) //nolint:errcheck
			for _, transportSum := range establishedTransports {
				if transportSum.Remote.Hex() == rPK.Hex() {
					log.Debugf("Established transport exist. Type: %s", transportSum.Type)
					return nil
				}
			}

			// Try the other direct types before the dmsg relay, skipping STCPR and SUDPH, which this
			// hook already handles with AR and NAT gating.
			directFallback := func() error {
				return tm.EnsureBestTransport(ctx, rPK, types.STCPR, types.SUDPH)
			}
			// Read the peer's advertised types from the AR feed, using HTTP only until it syncs.
			// dmsg needs no advertisement.
			advertised, fromFeed := v.arAdvertised(rPK)
			if !fromFeed {
				allTransports, err := v.arClient.Transports(ctx)
				if err != nil {
					log.WithError(err).Warn("failed to fetch AR transport")
				}
				if allTransports == nil && !v.conf.Transport.PublicAutoconnect {
					log.Warn("empty AR transports")
					return directFallback()
				}
				transports, ok := allTransports[rPK]
				if !ok {
					log.WithField("pk", rPK.String()).Warn("pk not found in the transports")
					return directFallback()
				}
				advertised = make(map[types.Type]bool, len(transports))
				for _, trans := range transports {
					advertised[types.Type(trans)] = true
				}
			} else if len(advertised) == 0 {
				log.WithField("pk", rPK.String()).Debug("peer has no address resolver binding")
				return directFallback()
			}

			// SUDPH needs a ready STUN client and a punchable NAT. It is checked lazily because the
			// wait takes up to 20s, and it is bounded so it cannot wedge.
			sudphUsable := func() (bool, error) {
				stunReady := false
				select {
				case <-v.stun.ready:
					stunReady = true
				case <-time.After(20 * time.Second):
					log.Warn("STUN not ready within 20s; skipping SUDPH for this peer")
				case <-ctx.Done():
					return false, ctx.Err()
				}
				// Without a ready STUN client we can't determine NAT type;
				// skip SUDPH rather than nil-deref v.stun.client.
				sc := v.stun.client.Load()
				if !stunReady || sc == nil {
					return false, nil
				}
				switch sc.NATType {
				case stun.NATSymmetric, stun.NATSymmetricUDPFirewall,
					stun.NATError, stun.NATUnknown, stun.NATBlocked:
					return false, nil
				}
				return true, nil
			}

			// Try each type in routing.transport_preference order until one works. The default is
			// stcpr, sudph, then dmsg.
			var lastErr error
			for _, nType := range types.PreferredOrder(types.STCPR, types.SUDPH, types.DMSG) {
				// Skip types this visor has no client for, which would only waste retries.
				if !tm.KnownNetwork(nType) {
					continue
				}
				switch nType {
				case types.DMSG:
					// As in EnsureBestTransport, a browser visor never creates a dmsg transport.
					if !transport.DmsgRelayFallback {
						continue
					}
				case types.STCPR:
					if !advertised[types.STCPR] {
						continue
					}
				case types.SUDPH:
					if !advertised[types.SUDPH] {
						continue
					}
					usable, err := sudphUsable()
					if err != nil {
						return err
					}
					if !usable {
						continue
					}
				}
				if v.autoTpCooldown.blocked(rPK, nType, time.Now()) {
					log.Debugf("Skipping automatic %s transport: it failed to this peer recently.", nType)
					lastErr = fmt.Errorf("automatic %s transport to %s failed recently", nType, rPK)
					continue
				}
				err := retrier.Do(ctx, func() error {
					_, err := tm.SaveTransport(ctx, rPK, nType, transport.LabelAutomatic)
					return err
				})
				if err == nil {
					v.autoTpCooldown.succeeded(rPK, nType)
					return nil
				}
				if ctx.Err() == nil {
					v.autoTpCooldown.failed(rPK, nType, time.Now())
				}
				log.Debugf("Establishing automatic %s transport failed.", nType)
				lastErr = err
			}

			return lastErr
		},
	}
}

func initRouter(ctx context.Context, v *Visor, log *logging.Logger) error {
	conf := v.conf.Routing

	// Resolve route finder URL: prefer HTTP, fall back to dmsghttp.
	rfURL := conf.RouteFinder
	if rfURL == "" && conf.RouteFinderDmsg != "" {
		rfURL = conf.RouteFinderDmsg
	}
	httpC, err := getHTTPClient(ctx, v, rfURL)
	if err != nil {
		return err
	}

	rfClient := rfclient.NewHTTP(rfURL, time.Duration(conf.RouteFinderTimeout), httpC, v.MasterLogger())
	logger := v.MasterLogger().PackageLogger("router")

	// Set up route group dialer with all available capabilities:
	// embedded RSN, transport relay, and DMSG fallback.
	var embeddedRSN router.EmbeddedSetupNode
	if v.embeddedRouteSetup != nil {
		log.WithField("route_setup_pk", v.embeddedRouteSetup.PK()).Info("Using embedded route setup-node for routing")
		embeddedRSN = v.embeddedRouteSetup
	}

	relayCache := router.NewRSNRelayCache(logger)
	// Cascade route setup is opt-in until its multihop data-plane bug is fixed.
	forceLegacy := !v.conf.Routing.EnableCascadeRouteSetup
	if forceLegacy {
		log.Info("Route setup using legacy direct-dial path (source-driven cascade disabled; set routing.enable_cascade_route_setup=true to opt in)")
	}
	rgDialer := router.NewSetupNodeDialerFull(embeddedRSN, relayCache, v.tpM, forceLegacy)

	if order := types.ParsePreferenceOrder(v.conf.Routing.TransportPreference); len(order) > 0 {
		types.SetPreferenceOrder(order)
		log.WithField("order", v.conf.Routing.TransportPreference).Info("Applied configured transport preference order")
	}

	// Tag route group logs with the app name, so 'cli proxy start --verbose' can filter them.
	appLookup := func(p routing.Port) (string, bool) {
		if v.procM == nil {
			return "", false
		}
		return v.procM.AppByPort(p)
	}
	// dialHook is set by the routing-policy block below (nil = no policy = a
	// zero-cost dial path). Threaded into visorcore.BuildRouter as Config.DialHook.
	var dialHook router.DialHook

	// Routing policy (RFC #2882), visor-wide or per app, with per app overriding. A real
	// Provider is needed or geo, transport and peer calls return zeros.
	{
		policyLogger := func(format string, args ...any) {
			log.Infof(format, args...)
		}
		var provider *visorPolicyProvider
		makeProvider := func() *visorPolicyProvider {
			if provider == nil {
				provider = newVisorPolicyProvider(v)
			}
			return provider
		}

		// Always install a Hook, which costs nothing without a policy and lets
		// SetAppRoutingPolicy work without a restart.
		hook := policy.NewHook(nil, policy.WithHookProvider(makeProvider()), policy.WithHookLogger(policyLogger))

		if pe, perr := loadPolicyEngine(v.conf.Routing.PolicyPerDial, makeProvider(), policyLogger); perr != nil {
			log.WithError(perr).Warn("Routing policy failed to load; visor will run without visor-wide policy.")
		} else if pe != nil {
			if werr := pe.watch(policyLogger); werr != nil {
				log.WithError(werr).Warn("Routing policy hot-reload watcher failed to start; policy still active but won't auto-reload.")
			}
			hook.SetDefault(pe.engine)
			v.pushCloseStack(pe.tag, pe.engine.Close)
			log.WithField("source", pe.engine.Source()).Info("Routing policy active.")
		}

		if v.conf.Launcher != nil {
			for _, app := range v.conf.Launcher.Apps {
				if app.RoutingPolicy == "" {
					continue
				}
				pe, perr := loadAppPolicyEngine(app.RoutingPolicy, makeProvider(), policyLogger)
				if perr != nil {
					log.WithError(perr).WithField("app", app.Name).Warn("Per-app routing policy failed to load; app will fall back to default policy.")
					continue
				}
				if pe == nil {
					continue
				}
				if werr := pe.watch(policyLogger); werr != nil {
					log.WithError(werr).WithField("app", app.Name).Warn("Per-app routing policy hot-reload watcher failed to start; policy still active but won't auto-reload.")
				}
				hook.RegisterApp(app.Name, pe.engine)
				appName := app.Name
				v.pushCloseStack(pe.tag+".app:"+appName, pe.engine.Close)
				log.WithField("app", appName).WithField("source", pe.engine.Source()).Info("Per-app routing policy active.")
			}
		}

		dialHook = hook
	}

	// Restore router knobs before the router is built, so early groups use them.
	restoreRouterKnobs(v, log)

	routeSetupHooks := getRouteSetupHooks(ctx, v, log)

	// Build the router through visorcore.BuildRouter, shared with the wasm edge so they
	// cannot drift.
	serveCtx, cancel := context.WithCancel(context.Background())
	r, err := visorcore.BuildRouter(serveCtx, visorcore.RouterDeps{
		DmsgC:                 v.dmsgC,
		PubKey:                v.conf.PK,
		SecKey:                v.conf.SK,
		TransportManager:      v.tpM,
		RouteFinder:           rfClient,
		PreferLocalRouteTo:    v.localGraphHasPeer,
		RouteGroupDialer:      rgDialer,
		SetupNodes:            v.conf.EffectiveRouteSetupNodes(),
		MinHops:               v.conf.Routing.MinHops,
		ParallelRouteSetup:    v.conf.Routing.ParallelRouteSetup,
		ExcludeTransportTypes: v.conf.Routing.RouteExcludeTransportTypes,
		NoTransit:             v.conf.Routing.NoTransit,
		AwaitSetupListener:    v.awaitSetupListener,
		Logger:                logger,
		MasterLogger:          v.MasterLogger(),
		AppLookup:             appLookup,
		DialHook:              dialHook,
		PolicyOnControlPorts:  v.conf.Routing.PolicyOnControlPorts,
		RulesGCInterval:       0, // 0 = DefaultRulesGCInterval (10s)
		SetupHooks:            routeSetupHooks,
		MuxFEC:                v.conf.Routing.MuxFEC,
		// Default ON: a nil field (older configs) or explicit true excludes
		// same-LAN peers as routing intermediates. See Routing.ExcludeSameLanHops.
		ExcludeSameLANHops: v.conf.Routing.ExcludeSameLanHops == nil || *v.conf.Routing.ExcludeSameLanHops,
		// SelfPublicIP feeds the same-LAN filter's NAT-hairpin check (a peer
		// reached at our own public IP). Read live from STUN; nil until resolved.
		SelfPublicIP: v.selfPublicIP,
	})
	if err != nil {
		cancel()
		return fmt.Errorf("failed to create router: %w", err)
	}

	v.pushCloseStack("router.serve", func() error {
		cancel()
		return r.Close()
	})

	v.initLock.Lock()
	v.rfClient = rfClient
	v.router = r
	v.initLock.Unlock()

	// Block re-creating a transport that routing rules use, so a remote visor or TPS cannot
	// break a live route.
	v.tpM.SetRouteChecker(func(tpID uuid.UUID) bool {
		return r.Rules() != nil && routeTableHasTransport(r, tpID)
	})

	// The transport-query listener is always on and answers only trusted RSNs, so peers can
	// route here without TPD holding our transports.
	{
		gw := &router.TransportQueryRPCGateway{
			LocalPK:     v.conf.PK,
			TrustedRSNs: func() []cipher.PubKey { return v.conf.EffectiveRouteSetupNodes() },
			TM:          v.tpM,
			Log:         logger,
		}
		go func() {
			if err := router.ServeTransportQueryListener(serveCtx, v.dmsgC, gw, logger); err != nil {
				logger.WithError(err).Warn("RSN-oracle transport-query listener stopped")
			}
		}()
	}

	// Source-side oracle: 2-hop routes from the destination's transports. On a miss the dial
	// falls back to the route-finder.
	{
		setupNodes := v.conf.EffectiveRouteSetupNodes()
		// Ask the destination's RSN-signed listener, or visor-RPC where whitelisted, for its
		// transports and build disjoint 2-hop legs without TPD.
		oracle := newCompositeDstOracle(
			router.NewDmsgRSNOracle(v.dmsgC, setupNodes, logger),
			newDmsgRPCTransportOracle(v.dmsgC, logger),
		)
		if oracle != nil {
			r.SetDstTransportOracle(oracle)
			logger.Info("RSN-oracle 2-hop route path wired (RSN-signed primary + visor-RPC bonus fallback)")
		} else {
			logger.Warn("RSN-oracle 2-hop route path: no oracle could be wired; inert")
		}
	}
	// 3-hop routes from the neighbors' own signed lists, read over transports.
	if lf, ok := r.(interface {
		SetTransportListFetcher(router.TransportListFetcher)
	}); ok {
		lf.SetTransportListFetcher(newTransportListFetcher(v))
	}

	return nil
}

// routeTableHasTransport returns true if the router's routing table has any
// active (non-timed-out) Forward or Intermediary rule referencing tpID.
func routeTableHasTransport(r router.Router, tpID uuid.UUID) bool {
	for _, rule := range r.Rules() {
		t := rule.Type()
		if t == routing.RuleForward || t == routing.RuleIntermediary {
			if rule.NextTransportID() == tpID {
				return true
			}
		}
	}
	return false
}

func initEmbeddedRouteSetup(ctx context.Context, v *Visor, log *logging.Logger) error {
	routeSetupSK := v.conf.Routing.RouteSetupSK
	if routeSetupSK == nil || *routeSetupSK == (cipher.SecKey{}) {
		log.Debug("No embedded route setup-node configured (route_setup_sk empty), skipping")
		return nil
	}

	routeSetupPK, err := routeSetupSK.PubKey()
	if err != nil {
		return fmt.Errorf("invalid route_setup_sk: %w", err)
	}
	log.WithField("route_setup_pk", routeSetupPK).Info("Starting embedded Route Setup Node")

	// A dmsg client with the setup-node keys. MinSessions follows sessions_count, since 0
	// connects to every server and disables idle reaping.
	rsMinSessions := 0
	if v.conf.Dmsg != nil {
		rsMinSessions = v.conf.Dmsg.SessionsCount
	}
	dmsgConf := &dmsg.Config{
		MinSessions: rsMinSessions,
		OnlyServers: dmsgc.OnlyServers(v.conf.Dmsg.Primary()),
		Protocol:    v.conf.Dmsg.Protocol,
	}
	dmsgConf.ClientType = "route_setup"

	// Resolve discovery URL: prefer HTTP, fall back to dmsghttp.
	discURL := v.conf.Dmsg.Discovery
	if discURL == "" && v.conf.Dmsg.DiscoveryDmsg != "" {
		discURL = v.conf.Dmsg.DiscoveryDmsg
	}
	httpC, err := getHTTPClient(ctx, v, discURL)
	if err != nil {
		return fmt.Errorf("embedded route setup-node: %w", err)
	}
	routeSetupDisc := dmsgdisc.NewHTTP(discURL, httpC, v.MasterLogger().PackageLogger("embedded_route_setup:disc"))
	routeSetupDmsgC := dmsg.NewClient(routeSetupPK, *routeSetupSK, routeSetupDisc, dmsgConf)
	routeSetupDmsgC.SetLogger(v.MasterLogger().PackageLogger("embedded_route_setup:dmsg"))

	go routeSetupDmsgC.Serve(ctx)

	select {
	case <-routeSetupDmsgC.Ready():
		log.Info("Embedded route setup-node dmsg client connected")
	case <-ctx.Done():
		return fmt.Errorf("context canceled waiting for route setup-node dmsg client")
	}
	// Seed service PKs before swapping in dmsgfirst, or the discovery dial recurses until the
	// stack overflows.
	v.seedDmsgServiceEntries(routeSetupDmsgC, log)
	// Same dmsgfirst upgrade as the main dmsgC, dialing through v.dmsgDC so dmsg-disc
	// resolves locally.
	v.initLock.Lock()
	primary := v.dmsgDC
	v.initLock.Unlock()
	upgradeDmsgDiscToDmsgOnly(routeSetupDmsgC, primary, v.conf.Dmsg, log)

	v.initLock.Lock()
	v.embeddedRouteSetup = &EmbeddedRouteSetup{
		dmsgC: routeSetupDmsgC,
		pk:    routeSetupPK,
		log:   log,
		stats: setupmetrics.NewCollector(setupmetrics.CollectorConfig{}),
	}
	v.initLock.Unlock()

	// Start the route setup-node listener to accept incoming requests from other visors
	go func() {
		if err := v.embeddedRouteSetup.Serve(ctx); err != nil {
			log.WithError(err).Error("Embedded route setup-node listener failed")
		}
	}()

	v.pushCloseStack("embedded_route_setup", func() error {
		return routeSetupDmsgC.Close()
	})
	return nil
}

// initNodeHealth initializes the node health tracker for TPS and RSN nodes.
func initNodeHealth(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		log.Warn("Dmsg client not available, skipping node health tracking")
		return nil
	}

	// Get configured TPS and RSN nodes (deployment + user merged)
	tpsNodes := v.conf.EffectiveTransportSetupPKs()
	rsnNodes := v.conf.EffectiveRouteSetupNodes()

	if len(tpsNodes) == 0 && len(rsnNodes) == 0 {
		log.Info("No TPS or RSN nodes configured, skipping node health tracking")
		return nil
	}

	log.WithField("tps_count", len(tpsNodes)).
		WithField("rsn_count", len(rsnNodes)).
		Info("Initializing node health tracker")

	v.nodeHealthTracker = NewNodeHealthTracker(v.dmsgC, log,
		func() []cipher.PubKey { return v.conf.EffectiveTransportSetupPKs() },
		func() []cipher.PubKey { return v.conf.EffectiveRouteSetupNodes() })
	v.nodeHealthTracker.Start(ctx)

	return nil
}

// restoreRouterKnobs replays saved router settings. A value no longer accepted is logged
// and skipped, so a stale config never stops the boot.
func restoreRouterKnobs(v *Visor, log *logging.Logger) {
	if v.conf == nil || v.conf.Routing == nil {
		return
	}
	for name, val := range v.conf.Routing.RouterSettings {
		if err := routersettings.Set(name, val); err != nil {
			log.WithError(err).WithField("knob", name).Warn("Persisted router setting rejected; the compiled default stands.")
		}
	}
	for app, vals := range v.conf.Routing.RouterAppSettings {
		for name, val := range vals {
			if err := routersettings.SetApp(app, name, val); err != nil {
				log.WithError(err).WithField("app", app).WithField("knob", name).
					Warn("Persisted per-app router setting rejected; the visor-wide value stands.")
			}
		}
	}
}

// selfPublicIP is this visor's public IP, read live from STUN; nil until it
// has resolved.
func (v *Visor) selfPublicIP() net.IP {
	if ip := v.stunPublicIP(); ip != "" {
		return net.ParseIP(ip)
	}
	return nil
}
