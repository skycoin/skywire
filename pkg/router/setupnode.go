// Package router pkg/router/setupnode.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
)

var log = logging.MustGetLogger("setup_node")

// Node performs routes setup operations over messaging channel.
type Node struct {
	dmsgC   *dmsg.Client
	pool    *ClientPool     // reusable RPC connections to remote visors
	cascade *CascadeBuilder // nil = cascade disabled (DMSG-only mode)
}

// DmsgClient returns the setup node's DMSG client.
// This allows other components (e.g. DMSG HTTP health) to share the same
// client instead of creating a second one with the same PK, which causes
// "error 306 - no associated listener" when streams route to the wrong client.
func (sn *Node) DmsgClient() *dmsg.Client {
	return sn.dmsgC
}

// NewNode constructs a new SetupNode. It gives up when ctx ends before the
// node reaches the dmsg network.
func NewNode(ctx context.Context, conf *SetupConfig) (*Node, error) {
	masterLogger := logging.NewMasterLogger()
	packageLogger := masterLogger.PackageLogger("node:disc")

	type setupNodeKey struct{}
	ctx = context.WithValue(ctx, setupNodeKey{}, true)

	// Single dmsg client with self-hosted dmsg-discovery — matches the
	// visor's post-#3136 bootstrap (pkg/visor/init_dmsg.go + pkg/dmsg/dmsgc/
	// dmsgc.go) and the transport-setup service in
	// pkg/deployment/tps/api/api.go. Plain-HTTP discovery
	// (conf.Dmsg.Discovery) is no longer supported for deployment
	// services; conf.Dmsg.DiscoveryDmsg is required.
	//
	// The seed-server set is conf.Dmsg.Servers plus the embedded servers of
	// the deployment whose discovery this is, deduped by Static PK. A private
	// deployment gets none of prod's servers. Same merge
	// shape as dmsgsrv.buildTransitDmsg (pkg/services/dmsgsrv/
	// dmsgsrv.go) so RSNs and dmsg-servers share the cold-start path.
	//
	// The previous code here spun a SECOND dmsg client via direct.StartDmsg
	// just to back the dmsg-HTTP transport, sharing conf.PK with the
	// main dmsgC. dmsg servers key sessions by client-PK with newest-
	// session-wins eviction (#3035), so the two clients evicted each
	// other on every shared server — the dual-client self-eviction storm
	// Alpha eliminated for the visor in #3136/#3139. The collapsed
	// pattern below uses ONE client whose http.Transport is itself,
	// resolving discovery via a registering-fallback that reads direct-
	// first (synthetic entries for the local PK + dmsg-service PKs) and
	// writes via dmsg-HTTP routed through the same client's sessions.
	servers := make([]*disc.Entry, 0, len(conf.Dmsg.Servers))
	seenPK := map[cipher.PubKey]struct{}{}
	addServer := func(e *disc.Entry) {
		if e == nil || e.Static.Null() || e.Server == nil {
			return
		}
		if _, ok := seenPK[e.Static]; ok {
			return
		}
		seenPK[e.Static] = struct{}{}
		servers = append(servers, e)
	}
	for _, e := range conf.Dmsg.Servers {
		addServer(e)
	}
	for _, e := range deployment.EmbeddedServersForDiscoveryDmsg(conf.Dmsg.DiscoveryDmsg) {
		addServer(e)
	}

	seedKeys := append(cipher.PubKeys{conf.PK}, dmsgServicePKsFromConf(conf)...)
	entries := direct.GetAllEntries(seedKeys, servers)
	directDisc := direct.NewClient(entries, masterLogger.PackageLogger("rsn:disc:direct"))

	httpC := &http.Client{}
	dmsgDisc := disc.NewHTTP(conf.Dmsg.DiscoveryDmsg, httpC, packageLogger)
	discClient := dmsgclient.NewRegisteringFallbackDiscClient(directDisc, dmsgDisc, masterLogger.PackageLogger("rsn:disc:fallback"))

	dmsgConf := &dmsg.Config{MinSessions: conf.Dmsg.SessionsCount}
	dmsgC := dmsg.NewClient(conf.PK, conf.SK, discClient, dmsgConf)
	for _, srv := range servers {
		dmsgC.SeedEntryCache(srv.Static, srv)
	}
	httpC.Transport = dmsghttp.MakeHTTPTransport(ctx, dmsgC)
	go dmsgC.Serve(ctx)

	log.WithField("local_pk", conf.PK).WithField("dmsg_conf", conf.Dmsg).
		WithField("disc_url", conf.Dmsg.DiscoveryDmsg).
		Info("Connecting to the dmsg network.")
	select {
	case <-dmsgC.Ready():
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	log.Info("Connected!")

	dialer := WrapDmsgClient(dmsgC)
	node := &Node{
		dmsgC: dmsgC,
		pool:  NewClientPool(dialer, DefaultPoolTTL),
	}

	// Always create a sign-capable cascade builder so any setup node can act
	// as a signing oracle for source-driven cascade setup out-of-the-box, with
	// no per-RSN config. Signing (signReserveCascades/signInstallCascades, via
	// BuildReserveMessage/BuildInstallMessage) only needs the RSN's identity
	// (PK/SK) — never a transport manager — so tm stays nil here. A source
	// visor running the source-driven cascade code can therefore ask ANY setup
	// node to sign at the source's request; setup nodes that predate this code
	// lack the CascadeSign* RPCs and the source transparently falls back to the
	// legacy DMSG @136 dialing model.
	//
	// The transport manager — needed only by the experimental embedded-send
	// path, where the RSN itself injects cascade messages down its own
	// transports — is wired separately by InitCascade, which replaces this
	// builder with a tm-backed one when both cascade config and a transport
	// manager are present.
	node.cascade = NewCascadeBuilder(log, conf.PK, conf.SK, nil)
	if conf.Cascade != nil {
		conf.Cascade.SetCascadeDefaults()
		node.cascade.SetTimeouts(conf.Cascade.ReserveTimeout, conf.Cascade.InstallTimeout)
		log.Info("Cascade route setup config present (embedded-send path eligible)")
	}

	return node, nil
}

// dmsgServicePKsFromConf extracts the public keys embedded in the
// setup-node's dmsg:// service URLs. These are added to the static
// seed entries built from conf.Dmsg.Servers so the bootstrap dmsg
// client can resolve them without HTTP discovery — same trick the
// visor uses in dmsgServicePKs() (pkg/visor/init_dmsg.go).
func dmsgServicePKsFromConf(conf *SetupConfig) cipher.PubKeys {
	candidates := []string{conf.Dmsg.DiscoveryDmsg}
	// TPD URL: dmsg-aware via scheme; AR URL: same. The setup-node's
	// other discovery URLs are HTTP-only today, but adding their dmsg
	// counterparts here is harmless and forward-compatible.
	if t := conf.TransportDiscovery; strings.HasPrefix(t, "dmsg://") {
		candidates = append(candidates, t)
	}
	if conf.Transport != nil {
		if a := conf.Transport.AddressResolver; strings.HasPrefix(a, "dmsg://") {
			candidates = append(candidates, a)
		}
	}

	var pks cipher.PubKeys
	for _, raw := range candidates {
		if !strings.HasPrefix(raw, "dmsg://") {
			continue
		}
		var addr dmsg.Addr
		if err := addr.Set(raw[len("dmsg://"):]); err != nil {
			continue
		}
		pks = append(pks, addr.PK)
	}
	return pks
}

// InitCascade initializes the cascade builder with a transport manager.
// Must be called after the RSN's transport manager is set up by the caller.
// This separation exists because the transport manager requires deployment-
// specific configuration (STCPR listen address, AR client, etc.) that the
// RSN's core doesn't control.
func (sn *Node) InitCascade(conf *SetupConfig, tm *transport.Manager) {
	if conf.Cascade == nil || tm == nil {
		return
	}
	cb := NewCascadeBuilder(log, conf.PK, conf.SK, tm)
	cb.SetTimeouts(conf.Cascade.ReserveTimeout, conf.Cascade.InstallTimeout)

	// Register the cascade ACK handler on the transport manager so
	// the builder can receive ACKs from cascade messages it sends.
	tm.SetCascadeHandler(func(p routing.Packet, mt *transport.ManagedTransport) {
		if p.Type() == routing.CascadeAckPacket {
			cb.HandleAck(p, mt)
		}
		// CascadeSetupPacket on RSN transports would be unexpected
		// (RSN doesn't process setup messages from others), but log
		// for debugging.
		if p.Type() == routing.CascadeSetupPacket {
			log.Warn("Received unexpected CascadeSetupPacket on RSN transport")
		}
	})

	sn.cascade = cb
	log.WithField("reserve_timeout", conf.Cascade.ReserveTimeout).
		WithField("install_timeout", conf.Cascade.InstallTimeout).
		Info("Cascade builder initialized")
}

// Pool returns the setup node's connection pool.
func (sn *Node) Pool() *ClientPool {
	return sn.pool
}

// Close closes the connection pool and underlying dmsg client.
func (sn *Node) Close() error {
	if sn == nil {
		return nil
	}
	if sn.pool != nil {
		sn.pool.Close()
	}
	return sn.dmsgC.Close()
}

// maxConcurrentHandlers bounds how many route setup requests the
// setup-node processes simultaneously. Each handler dials ~2-6 remote
// visors, and each dial reserves one ephemeral porter port (16 384
// ports total). Without a cap, a burst of requests (e.g. after a
// network restart when all visors reconnect at once) can exhaust the
// ephemeral port space, causing a death spiral: new dials fail
// immediately with "ephemeral port space exhausted", but in-flight
// handlers hold their ports for up to handlerTimeout (70 s), so the
// port space stays full. 512 concurrent handlers × ~6 ports ≈ 3 072
// ports at peak, leaving ample headroom.
const maxConcurrentHandlers = 512

// Serve starts transport listening loop.
func (sn *Node) Serve(ctx context.Context, m setupmetrics.Metrics) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	const dmsgPort = skyenv.DmsgSetupPort
	const timeout = 30 * time.Second

	log.WithField("dmsg_port", dmsgPort).Info("Starting listener.")
	lis, err := sn.dmsgC.Listen(skyenv.DmsgSetupPort)
	if err != nil {
		return fmt.Errorf("failed to listen on dmsg port %d: %v", skyenv.DmsgSetupPort, lis)
	}
	go func() {
		<-ctx.Done()
		if err := lis.Close(); err != nil {
			log.WithError(err).Warn("Dmsg listener closed with non-nil error.")
		}
	}()

	// Porter watchdog: periodically sweep stale ephemeral port reservations
	// and log usage. The embedded RSN (pkg/visor/embedded_route_setup.go) runs
	// the same loop; without it here, the standalone setup-node container
	// leaks reservations until the 16K ephemeral range saturates and every
	// new dial fails with "ephemeral port space exhausted" (observed: ~13
	// ports/min in prod, full exhaustion in ~20h). Sweep age matches the
	// pool TTL — anything older than that should have been freed already.
	const porterMaxAge = 5 * time.Minute
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		var lastCount int
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				swept := sn.dmsgC.SweepStalePorterEntries(porterMaxAge)
				diag := sn.dmsgC.PorterDiag()
				delta := diag.Ephemeral - lastCount
				if diag.Ephemeral > 100 || delta > 0 || swept > 0 {
					log.WithField("ephemeral", diag.Ephemeral).
						WithField("delta_60s", delta).
						WithField("swept", swept).
						WithField("pool_size", sn.pool.Size()).
						Warn("Setup-node porter watchdog")
				}
				lastCount = diag.Ephemeral
			}
		}
	}()

	// handlerTimeout is the hard deadline for an entire RPC handler goroutine.
	// This covers the full lifecycle: dial to remote visors, reserve IDs,
	// broadcast rules, and return response. It must be longer than the
	// per-request timeout used in DialRouteGroup (which is `timeout`=30s)
	// to allow for orderly context cancellation before the connection is
	// forcibly closed.
	const handlerTimeout = 2*timeout + 10*time.Second // 70s

	// Semaphore to limit concurrent handler goroutines.
	sem := make(chan struct{}, maxConcurrentHandlers)

	// Start transport-level RPC accept loop if cascade is enabled.
	// Visors that have a direct "setup" transport (or relay through a neighbor)
	// send SetupRPCPacket virtual streams instead of DMSG.
	if sn.cascade != nil && sn.cascade.tm != nil {
		setupMux := transport.NewVStreamMux(sn.cascade.tm, routing.SetupRPCPacket, log)
		sn.cascade.tm.SetSetupRPCHandler(setupMux.HandlePacket)

		context.AfterFunc(ctx, func() { setupMux.Close() }) //nolint:errcheck,gosec
		go func() {
			defer setupMux.Close() //nolint:errcheck,gosec
			for {
				stream, err := setupMux.Accept()
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					log.WithError(err).Warn("SetupRPC vstream accept failed")
					return
				}

				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					stream.Close() //nolint:errcheck,gosec
					return
				}

				handlerCtx, handlerCancel := context.WithTimeout(ctx, handlerTimeout)
				gw := &SetupRPCGateway{
					Metrics: m,
					Ctx:     handlerCtx,
					Conn:    nil, // no raw conn for vstream handlers
					ReqPK:   stream.RemotePK(),
					Dialer:  WrapDmsgClient(sn.dmsgC),
					Pool:    sn.pool,
					Cascade: sn.cascade,
					Timeout: timeout,
				}
				rpcS := rpc.NewServer()
				if err := RegisterSetupRPCGateway(rpcS, rpcName, gw); err != nil {
					log.WithError(err).Error("Failed to register vstream RPC gateway")
					stream.Close()  //nolint:errcheck,gosec
					handlerCancel() //nolint:gosec
					<-sem
					continue
				}
				go func() {
					// A virtual stream has no deadlines, so its end is the only way
					// to free the slot of a peer that sends nothing.
					stopClose := context.AfterFunc(handlerCtx, func() { stream.Close() }) //nolint:errcheck,gosec
					defer func() {
						if r := recover(); r != nil {
							logging.LogRecovered(log, "setup RPC stream handler", r)
						}
						stopClose()
						handlerCancel()
						stream.Close() //nolint:errcheck,gosec
						<-sem
					}()
					rpcS.ServeConn(stream)
				}()
			}
		}()
		log.Info("SetupRPC virtual stream accept loop started (transport-level)")
	}

	log.WithField("dmsg_port", dmsgPort).
		WithField("max_concurrent", maxConcurrentHandlers).
		Info("Accepting dmsg streams.")
	for {
		conn, err := lis.AcceptStream()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, dmsg.ErrEntityClosed) {
				return err
			}
			log.WithError(err).Warn("Failed to accept dmsg stream, continuing...")
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(setupAcceptErrorPause):
			}
			continue
		}

		// Acquire a handler slot. If all slots are busy, block until one
		// frees up or the context is canceled. This back-pressures the
		// accept loop, which is safe — the DMSG listener buffers pending
		// streams, and visors retry on timeout.
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			conn.Close() //nolint:errcheck,gosec,gosec
			return nil
		}

		// Derive a per-handler context so that if the handler takes too long,
		// all downstream operations (MakeMap dials, RPC calls) are canceled.
		handlerCtx, handlerCancel := context.WithTimeout(ctx, handlerTimeout)

		gw := &SetupRPCGateway{
			Metrics: m,
			Ctx:     handlerCtx,
			Conn:    conn,
			ReqPK:   conn.RemoteAddr().(dmsg.Addr).PK,
			Dialer:  WrapDmsgClient(sn.dmsgC),
			Pool:    sn.pool,
			Cascade: sn.cascade,
			Timeout: timeout,
		}
		rpcS := rpc.NewServer()
		if err := RegisterSetupRPCGateway(rpcS, rpcName, gw); err != nil {
			log.WithError(err).Error("Failed to register RPC gateway")
			conn.Close()    //nolint:errcheck,gosec,gosec
			handlerCancel() //nolint:gosec
			<-sem           // release the slot
			continue
		}
		go func() {
			defer func() {
				if r := recover(); r != nil {
					logging.LogRecovered(log, "setup RPC handler", r)
				}
				handlerCancel()
				conn.Close() //nolint:errcheck,gosec,gosec
				<-sem        // release the handler slot
			}()
			// Set a hard deadline on the connection itself as a backstop.
			// If context cancellation fails to propagate (e.g., ServeConn blocks
			// on a read), the OS will close the connection after this deadline.
			conn.SetDeadline(time.Now().Add(handlerTimeout)) //nolint:errcheck,gosec,gosec
			rpcS.ServeConn(conn)
		}()
	}
}

// setupAcceptErrorPause keeps an accept that fails at once from using a core.
const setupAcceptErrorPause = 100 * time.Millisecond

// ErrCircuitOpen is returned by CreateRouteGroup when the per-
// destination circuit breaker has short-circuited a setup attempt. It
// is distinct from a dial failure so callers and stats can tell the
// difference between "this destination is known bad, skipping" and
// "we tried and failed again".
var ErrCircuitOpen = fmt.Errorf("route setup: destination circuit breaker open")

// CreateRouteGroup creates a route group by communicating with routers used within the bidirectional route.
// The following steps are taken:
// * Check the validity of bi route input.
// * Consult the per-destination circuit breaker; fast-fail if open.
// * Route IDs are reserved from the routers.
// * Intermediary rules are broadcasted to the intermediary routers.
// * Edge rules are broadcasted to the responding router.
// * Edge rules is returned (to the initiating router).
func CreateRouteGroup(ctx context.Context, dialer network.Dialer, pool *ClientPool, cascade *CascadeBuilder, biRt routing.BidirectionalRoute, metrics setupmetrics.Metrics) (resp routing.EdgeRules, err error) {
	log := logging.MustGetLogger(fmt.Sprintf("request:%s->%s", biRt.Desc.SrcPK(), biRt.Desc.DstPK()))
	log.Info("Processing request.")
	// If the metrics implementation is a Collector, use the richer
	// RecordRouteContext so the resulting StatsSnapshot includes src /
	// dst / hop-count. Fall back to the legacy RecordRoute for the
	// Victoria Metrics / Empty implementations which don't track per-
	// request context.
	hopCount := len(biRt.Forward)
	collector, haveCollector := metrics.(*setupmetrics.Collector)
	// probes carries the half-open circuit-breaker slots this request is
	// admitted through (destination and/or intermediates). The deferred
	// closure below resolves every one of them however this request ends
	// — success, dial failure, or a bail-out before any dial — so a probe
	// can never outlive the request that took it.
	var probes setupmetrics.ProbeHolder
	if haveCollector {
		defer collector.RecordRouteContextProbes(ctx, biRt.Desc.SrcPK(), biRt.Desc.DstPK(), hopCount, &probes)(&err)
	} else {
		defer metrics.RecordRoute()(&err)
	}

	// Consult the per-destination circuit breaker. If the breaker is
	// open we short-circuit the entire setup path — no dial work, no
	// session usage, no concurrent-worker slot held for ~10s. This
	// matters for destinations that have accumulated thousands of
	// consecutive id_reservation failures (a dead visor still in
	// discovery) because one breaker decision saves ~10s of work per
	// attempt.
	if haveCollector {
		if ok, reason := collector.AllowDestination(biRt.Desc.DstPK(), &probes); !ok {
			log.Debugf("circuit breaker: %s", reason)
			return routing.EdgeRules{}, fmt.Errorf("%w: %s", ErrCircuitOpen, reason)
		}
		// Also short-circuit if any intermediate on the forward path
		// has an open breaker. Skipping the last Forward hop's .To
		// (that's the destination, already checked above). The
		// pre-check saves the ~10s id_reservation timeout per known-
		// bad intermediate, which is the whole point of breakers.
		for i, h := range biRt.Forward {
			if i == len(biRt.Forward)-1 {
				break
			}
			if ok, reason := collector.AllowIntermediate(h.To, &probes); !ok {
				log.Debugf("circuit breaker (intermediate): %s", reason)
				return routing.EdgeRules{}, fmt.Errorf("%w: intermediate %s", ErrCircuitOpen, reason)
			}
		}
	}

	// Ensure bi routes input is valid.
	if err = biRt.Check(); err != nil {
		return routing.EdgeRules{}, err
	}

	// Try the embedded-send cascade path only when the builder has a transport
	// manager — i.e. this RSN is configured to inject cascade messages down its
	// own transports (the experimental embedded model). A sign-only builder
	// (tm == nil) skips straight to DMSG here; its signing role is exercised
	// separately via the CascadeSign* RPCs that a source visor drives.
	if cascade != nil && cascade.tm != nil {
		cascadeResp, cascadeErr := createRouteGroupCascade(ctx, log, cascade, biRt)
		if cascadeErr == nil {
			return cascadeResp, nil
		}
		log.WithError(cascadeErr).Warn("Cascade route setup failed, falling back to DMSG")
	}

	// DMSG-based path (existing protocol).
	// Reserve route IDs from remote routers.
	rtIDR, err := ReserveRouteIDs(ctx, log, dialer, pool, biRt)
	if err != nil {
		return routing.EdgeRules{}, err
	}
	defer func() {
		if err != nil {
			// On failure, discard connections (they may be broken).
			log.Debug("Discarding route id reserver connections (error path).")
			rtIDR.Close() //nolint:errcheck,gosec,gosec
		} else if pool != nil {
			// On success, return connections to pool for reuse.
			log.Debug("Returning route id reserver connections to pool.")
			rtIDR.ReturnToPool(pool)
		} else {
			log.WithError(rtIDR.Close()).Debug("Closing route id reserver.")
		}
	}()

	// Track rules as they are installed on remote hops so a later failure can
	// tear them down instead of orphaning them (each orphan pins its
	// NextTransportID against teardown until the ~10-min keepalive GC). This
	// defer is registered AFTER the rtIDR defer above, so by LIFO it runs
	// FIRST — while the idReserver's per-PK clients are still live.
	installed := newInstalledRules()
	defer func() {
		if err != nil {
			installed.teardown(ctx, log, rtIDR)
		}
	}()

	// Generate forward and reverse routes.
	fwdRt, revRt := biRt.ForwardAndReverse()
	srcPK := biRt.Desc.Src()
	dstPK := biRt.Desc.Dst()

	// Generate routing rules (for edge and intermediary routers) that are to be sent.
	// Rules are grouped by rule type [FWD, REV, INTER].
	fwdRules, revRules, interRules, err := GenerateRules(rtIDR, []routing.Route{fwdRt, revRt})
	if err != nil {
		return routing.EdgeRules{}, err
	}
	initEdge := routing.EdgeRules{Desc: revRt.Desc, Forward: fwdRules[srcPK.String()][0], Reverse: revRules[srcPK.String()][0]}
	respEdge := routing.EdgeRules{Desc: fwdRt.Desc, Forward: fwdRules[dstPK.String()][0], Reverse: revRules[dstPK.String()][0]}

	log.Infof("Generated routing rules:\nInitiating edge: %v\nResponding edge: %v\nIntermediaries: %v",
		initEdge.String(), respEdge.String(), interRules.String())

	// Broadcast intermediary rules to intermediary routers. Pass the tracker
	// so each hop's successful install is recorded for teardown-on-failure.
	if err = BroadcastIntermediaryRules(ctx, log, rtIDR, interRules, installed); err != nil {
		return routing.EdgeRules{}, err
	}

	// Broadcast rules to responding router.
	log.Debug("Broadcasting responding rules...")
	ok, err := rtIDR.Client(biRt.Desc.DstPK()).AddEdgeRules(ctx, respEdge)
	if err != nil || !ok {
		return routing.EdgeRules{}, fmt.Errorf("failed to broadcast rules to destination router: %v", err)
	}
	// Destination edge installed successfully — track it too, so any failure
	// step added below this point still tears it down.
	installed.add(biRt.Desc.DstPK(), respEdge.Forward, respEdge.Reverse)

	// Return rules to initiating router.
	return initEdge, nil
}

// ReserveRouteIDs dials to all routers and reserves required route IDs from them.
// The number of route IDs to be reserved per router, is extrapolated from the 'route' input.
func ReserveRouteIDs(ctx context.Context, log logging.FieldLogger, dialer network.Dialer, pool *ClientPool, route routing.BidirectionalRoute) (idR IDReserver, err error) {
	log.Debug("Reserving route IDs...")
	defer func() {
		if err != nil {
			log.WithError(err).Warn("Failed to reserve route IDs.")
		}
	}()

	idR, err = NewIDReserver(ctx, dialer, pool, [][]routing.Hop{route.Forward, route.Reverse})
	if err != nil {
		return nil, fmt.Errorf("failed to instantiate route id reserver: %w", err)
	}
	defer func() {
		if err != nil {
			log.WithError(idR.Close()).Warn("Closing router clients due to error.")
		}
	}()

	if err = idR.ReserveIDs(ctx); err != nil {
		return idR, fmt.Errorf("failed to reserve route ids: %w", err)
	}
	return idR, nil
}

// GenerateRules generates rules for given forward and reverse routes.
// The outputs are as follows:
// - maps that relate slices of forward, consume and intermediary routing rules to a given visor's public key.
// - an error (if any).
func GenerateRules(idR IDReserver, routes []routing.Route) (fwdRules, revRules, interRules RulesMap, err error) {
	fwdRules = make(RulesMap)
	revRules = make(RulesMap)
	interRules = make(RulesMap)

	for _, route := range routes {
		// 'firstRID' is the first visor's key routeID
		firstRID, ok := idR.PopID(route.Hops[0].From)
		if !ok {
			return nil, nil, nil, ErrNoKey
		}

		desc := route.Desc
		srcAddr := desc.Src()
		dstAddr := desc.Dst()
		srcPort := desc.SrcPort()
		dstPort := desc.DstPort()

		var rID = firstRID

		for i, hop := range route.Hops {
			nxtRID, ok := idR.PopID(hop.To)
			if !ok {
				return nil, nil, nil, ErrNoKey
			}

			var port routing.Port
			if desc.DstPK() == hop.From {
				port = dstPort
			}
			if desc.SrcPK() == hop.From {
				port = srcPort
			}
			addr := routing.Addr{
				PubKey: hop.From,
				Port:   port,
			}
			if i == 0 {
				rule := routing.ForwardRule(route.KeepAlive, rID, nxtRID, hop.TpID, srcAddr.PubKey, dstAddr.PubKey, srcPort, dstPort)
				fwdRules[addr.String()] = append(fwdRules[addr.String()], rule)
			} else {
				rule := routing.IntermediaryForwardRule(route.KeepAlive, rID, nxtRID, hop.TpID)
				interRules[addr.String()] = append(interRules[addr.String()], rule)
			}

			rID = nxtRID
		}

		rule := routing.ConsumeRule(route.KeepAlive, rID, srcAddr.PubKey, dstAddr.PubKey, srcPort, dstPort)
		revRules[dstAddr.String()] = append(revRules[dstAddr.String()], rule)
	}

	return fwdRules, revRules, interRules, nil
}

// BroadcastIntermediaryRules broadcasts routing rules to the intermediary routers.
// On each hop's successful install it records the installed RouteIDs into
// `installed` (when non-nil) so a later setup failure can tear them down
// instead of orphaning them.
func BroadcastIntermediaryRules(ctx context.Context, log logging.FieldLogger, rtIDR IDReserver, interRules RulesMap, installed *installedRules) (err error) {
	log.WithField("intermediary_routers", len(interRules)).Debug("Broadcasting intermediary rules...")
	defer func() {
		if err != nil {
			log.WithError(err).Warn("Failed to broadcast intermediary rules.")
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, len(interRules))
	defer close(errCh)

	for addr, rules := range interRules {
		var pk cipher.PubKey
		stringPK := strings.Split(addr, ":")
		err = pk.Set(stringPK[0])
		if err != nil {
			return err
		}
		go func(pk cipher.PubKey, rules []routing.Rule) {
			// Same RST-race fix as idReserver.ReserveIDs: do NOT cancel the
			// shared ctx when one intermediary's AddIntermediaryRules fails —
			// that propagated to every sibling goroutine, whose Client.call()
			// closed the underlying pooled DMSG stream on ctx.Done(), RST-ing
			// healthy intermediaries mid-broadcast and leaving a half-installed
			// route. firstError below waits for all N and returns the first
			// error; each call is bounded by its own per-call rpcDeadline.
			ok, err := rtIDR.Client(pk).AddIntermediaryRules(ctx, rules)
			if err == nil && ok && installed != nil {
				installed.add(pk, rules...)
			}
			errCh <- err
		}(pk, rules)
	}

	return firstError(len(interRules), errCh)
}

// installedRules tracks, per remote hop PK, the RouteIDs that CreateRouteGroup
// has successfully installed, so a later setup failure can tear them down
// instead of orphaning them. The RouteID stored per rule is its KeyRouteID —
// the key under which the installing router stores the rule and therefore the
// exact ID its DelRules expects.
type installedRules struct {
	mu sync.Mutex
	m  map[cipher.PubKey][]routing.RouteID
}

func newInstalledRules() *installedRules {
	return &installedRules{m: make(map[cipher.PubKey][]routing.RouteID)}
}

func (ir *installedRules) add(pk cipher.PubKey, rules ...routing.Rule) {
	if len(rules) == 0 {
		return
	}
	ir.mu.Lock()
	defer ir.mu.Unlock()
	for _, rule := range rules {
		ir.m[pk] = append(ir.m[pk], rule.KeyRouteID())
	}
}

// teardown best-effort deletes every tracked rule from its hop, reusing the
// idReserver's live per-PK clients. It runs only on the error path. If the
// inbound ctx is already done (the common trigger — setup failed on a
// deadline), it derives a fresh bounded context so the teardown RPCs still get
// sent: cleanup must not be skipped just because the request that necessitated
// it timed out. Errors are logged, never returned — this is cleanup.
func (ir *installedRules) teardown(ctx context.Context, log logging.FieldLogger, rtIDR IDReserver) {
	ir.mu.Lock()
	snapshot := make(map[cipher.PubKey][]routing.RouteID, len(ir.m))
	for pk, ids := range ir.m {
		if len(ids) > 0 {
			snapshot[pk] = ids
		}
	}
	ir.mu.Unlock()
	if len(snapshot) == 0 {
		return
	}

	tctx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(context.Background(), rpcDeadline)
		defer cancel()
	}

	var wg sync.WaitGroup
	for pk, ids := range snapshot {
		client := rtIDR.Client(pk)
		if client == nil {
			log.WithField("hop", pk).Debug("orphan-rule teardown: no live client for hop; skipping")
			continue
		}
		wg.Add(1)
		go func(pk cipher.PubKey, ids []routing.RouteID, client *Client) {
			defer wg.Done()
			if _, err := client.DelRules(tctx, ids); err != nil {
				log.WithError(err).WithField("hop", pk).
					Debug("orphan-rule teardown: DelRules failed (rules will GC in ~10m)")
				return
			}
			log.WithField("hop", pk).WithField("count", len(ids)).
				Debug("orphan-rule teardown: deleted installed rules")
		}(pk, ids, client)
	}
	wg.Wait()
}
