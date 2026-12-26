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

// DmsgClient returns the node's dmsg client so others can share it. A second client with the
// same PK causes "error 306 - no associated listener".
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

	// Use one dmsg client with dmsg-discovery, like the visor (#3136). A second client with the
	// same PK would be evicted by servers, newest session wins (#3035).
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

	// Always build a sign-only cascade builder (tm nil) so any setup node can sign for
	// source-driven setup. InitCascade replaces it with a transport-backed one.
	node.cascade = NewCascadeBuilder(log, conf.PK, conf.SK, nil)
	if conf.Cascade != nil {
		conf.Cascade.SetCascadeDefaults()
		node.cascade.SetTimeouts(conf.Cascade.ReserveTimeout, conf.Cascade.InstallTimeout)
		log.Info("Cascade route setup config present (embedded-send path eligible)")
	}

	return node, nil
}

// dmsgServicePKsFromConf returns the PKs in the dmsg:// service URLs, seeded so the
// bootstrap client resolves them without HTTP discovery.
func dmsgServicePKsFromConf(conf *SetupConfig) cipher.PubKeys {
	candidates := []string{conf.Dmsg.DiscoveryDmsg}
	// TPD and AR URLs are dmsg-aware by scheme. Other URLs are HTTP only today.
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

// InitCascade initializes the cascade builder with a transport manager. Call it after the
// caller has set up that manager with its deployment-specific config.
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
		// The RSN does not handle setup messages from others, so log them for debugging.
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

// maxConcurrentHandlers caps simultaneous setups so bursts cannot exhaust the 16384
// ephemeral ports, which handlers hold for up to 70s.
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

	// Sweep stale ephemeral port reservations, or they leak until every dial fails with
	// "ephemeral port space exhausted". The sweep age matches the pool TTL.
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

	// handlerTimeout is the hard deadline for a whole RPC handler. It must exceed the
	// DialRouteGroup timeout so context cancellation happens before a forced close.
	const handlerTimeout = 2*timeout + 10*time.Second // 70s

	// Semaphore to limit concurrent handler goroutines.
	sem := make(chan struct{}, maxConcurrentHandlers)

	// With cascade on, accept SetupRPCPacket streams from visors over transports, not DMSG.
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

		// Blocking for a handler slot back-pressures the accept loop. This is safe because the
		// listener buffers streams and visors retry on timeout.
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
			// A hard connection deadline as a backstop in case cancellation does not propagate.
			conn.SetDeadline(time.Now().Add(handlerTimeout)) //nolint:errcheck,gosec,gosec
			rpcS.ServeConn(conn)
		}()
	}
}

// setupAcceptErrorPause keeps an accept that fails at once from using a core.
const setupAcceptErrorPause = 100 * time.Millisecond

// ErrCircuitOpen is returned by CreateRouteGroup when the destination's breaker skips the
// attempt. It is distinct from a dial failure for callers and stats.
var ErrCircuitOpen = fmt.Errorf("route setup: destination circuit breaker open")

// CreateRouteGroup validates the route, checks the breaker, reserves route IDs, sends rules
// to intermediaries and the responder, and returns the initiator's edge rules.
func CreateRouteGroup(ctx context.Context, dialer network.Dialer, pool *ClientPool, cascade *CascadeBuilder, biRt routing.BidirectionalRoute, metrics setupmetrics.Metrics) (resp routing.EdgeRules, err error) {
	log := logging.MustGetLogger(fmt.Sprintf("request:%s->%s", biRt.Desc.SrcPK(), biRt.Desc.DstPK()))
	log.Info("Processing request.")
	// A Collector records src, dst and hop count. Other implementations use RecordRoute, which
	// keeps no request context.
	hopCount := len(biRt.Forward)
	collector, haveCollector := metrics.(*setupmetrics.Collector)
	// probes holds the half-open slots this request takes. The deferred closure releases every
	// one however the request ends.
	var probes setupmetrics.ProbeHolder
	if haveCollector {
		defer collector.RecordRouteContextProbes(ctx, biRt.Desc.SrcPK(), biRt.Desc.DstPK(), hopCount, &probes)(&err)
	} else {
		defer metrics.RecordRoute()(&err)
	}

	// An open destination breaker skips the whole setup, saving about 10s of work and a worker
	// slot per attempt to a dead visor.
	if haveCollector {
		if ok, reason := collector.AllowDestination(biRt.Desc.DstPK(), &probes); !ok {
			log.Debugf("circuit breaker: %s", reason)
			return routing.EdgeRules{}, fmt.Errorf("%w: %s", ErrCircuitOpen, reason)
		}
		// Also skip if a forward intermediate has an open breaker. The last hop's To is the
		// destination, already checked above.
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

	// Use embedded-send cascade only when the RSN has a transport manager. A sign-only builder
	// goes to DMSG, and its signing is used by the CascadeSign* RPCs.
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

	// Track installed rules so a later failure can remove them. This defer is registered after
	// rtIDR's, so it runs first while the reserver clients are still live.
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

// GenerateRules maps the forward, consume and intermediary rules of the forward and reverse
// routes to each visor's public key.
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

// BroadcastIntermediaryRules sends rules to intermediaries and records installed RouteIDs
// in installed (if non-nil) so a failed setup can remove them.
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
			// Do not cancel the shared ctx when one hop fails. Siblings would close their pooled
			// streams and RST healthy hops. firstError waits for all and rpcDeadline bounds each.
			ok, err := rtIDR.Client(pk).AddIntermediaryRules(ctx, rules)
			if err == nil && ok && installed != nil {
				installed.add(pk, rules...)
			}
			errCh <- err
		}(pk, rules)
	}

	return firstError(len(interRules), errCh)
}

// installedRules tracks the KeyRouteIDs installed per hop, the IDs DelRules expects, so a
// failed setup can remove them.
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

// teardown deletes tracked rules on the error path, best effort. It uses a fresh context if
// ctx is done, so cleanup still runs after a deadline.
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
