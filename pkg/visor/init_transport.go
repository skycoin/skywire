// Package visor pkg/visor/init_transport.go c3-vis-core
// init_transport.go contains transport initialization logic.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/ccding/go-stun/stun"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appdisc"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/stcp"
	ts "github.com/skycoin/skywire/pkg/transport/setup"
	"github.com/skycoin/skywire/pkg/transport/tpdclient"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/visor/visorcore"
	"github.com/skycoin/skywire/pkg/vpn"
)

func initAddressResolver(ctx context.Context, v *Visor, log *logging.Logger) error {
	v.installNetworkPolicy()
	conf := v.conf.Transport

	// The address resolver is dmsg only. getHTTPClient rejects a non-dmsg URL so a clearnet AR
	// fails loudly. Legacy dual configs keep the dmsg URL in AddressResolverDmsg.
	arURL := conf.AddressResolverDmsg
	if arURL == "" {
		arURL = conf.AddressResolver
	}
	if arURL == "" {
		return fmt.Errorf("address resolver URL not configured")
	}

	httpC, err := getHTTPClient(ctx, v, arURL)
	if err != nil {
		return err
	}

	// AR is dmsg://-routed, so the v6-forced clearnet client (#1525 Phase 2b,
	// only meaningful for a plain-HTTP AR over raw TCP) is gone — pass nil.

	// Start with an empty public IP. Looking it up here would block RPC (cli, tr, ar) for tens of
	// seconds, so SetPublicIP pushes it later and BindSTCPR waits for it.
	arClient, err := addrresolver.NewHTTP(arURL, v.conf.PK, v.conf.SK, httpC, nil, "", "", log, v.MasterLogger())
	if err != nil {
		err = fmt.Errorf("failed to create address resolver client: %w", err)
		return err
	}
	// A negative ar_transport_limit keeps this visor out of the resolver. It
	// still resolves peers, so it can dial them.
	if !v.advertisesReach() {
		if d, ok := arClient.(addrresolver.BindDisabler); ok {
			d.DisableBinding()
		}
		log.Info("AR registration disabled (ar_transport_limit < 0)")
		if v.conf.Transport.PublicAutoconnect {
			log.Warn("ar_transport_limit < 0 conflicts with public_autoconnect — public visors must be discoverable")
		}
	}
	// Resolve stcpr, squicr and swtr peers from the resident bindings feed
	// (ar_resolve_cxo.go); GET /resolve answers what it cannot.
	if fp, ok := arClient.(interface {
		SetResolveFastPath(addrresolver.FastResolve)
	}); ok {
		fp.SetResolveFastPath(v.resolveFast)
	}

	v.initLock.Lock()
	v.arClient = arClient
	v.initLock.Unlock()

	doneCh := make(chan struct{}, 1)
	v.pushCloseStack("address_resolver", func() error {
		doneCh <- struct{}{}
		return nil
	})

	// This uses v.ctx, since the init ctx is canceled on return and would kill the lookup.
	go v.resolvePublicIPForAR(arClient, log) //nolint:gosec // G118: intentional — uses v.ctx, not the request-scoped init ctx (which is canceled when init returns)

	return nil
}

// resolvePublicIPForAR pushes the public IP and geo to the AR client in the background. It
// always calls SetPublicIP, even with empty values, to release the bind path's wait.
func (v *Visor) resolvePublicIPForAR(arClient addrresolver.APIClient, log *logging.Logger) {
	ctx := v.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	r := v.lookupPublicIP(ctx, log)
	v.applyPublicIP(arClient, r)
}

// publicIPResult is one determination of the visor's public addresses.
type publicIPResult struct {
	v4, v6 string
	geo    *GeoData
	source string // "dmsg", "stun" or "" when none was found
}

// lookupPublicIP asks a connected dmsg-server for the public IP and geo, falls back to STUN,
// then learns both IP families from the connected dmsg sessions (#1525 Phase 2c).
func (v *Visor) lookupPublicIP(ctx context.Context, log *logging.Logger) publicIPResult {
	var r publicIPResult
	// The server adds geo from its own GeoIP DB. Older servers return an empty GeoCountry, so we
	// use the embedded LookupGeo then. STUN is the last resort.
	lookupCtx, lookupCancel := context.WithTimeout(ctx, 10*time.Second)
	resp, err := v.dmsgC.LookupIPGeo(lookupCtx, nil)
	lookupCancel()
	if err != nil {
		log.WithError(err).Debug("Failed to get public IP+geo from dmsg server, trying STUN")
		select {
		case <-v.stun.ready:
		case <-time.After(20 * time.Second):
			log.Warn("STUN not ready within 20s; proceeding without a STUN-derived public IP")
		case <-ctx.Done():
			return r
		}
		if ip := v.stunPublicIP(); ip != "" {
			r.v4, r.source = ip, "stun"
			log.WithField("public_ip", ip).Debug("Got public IP from STUN")
		} else {
			log.Warn("Failed to determine public IP from dmsg and STUN")
		}
	} else {
		r.v4, r.source = resp.IP.String(), "dmsg"
		log.WithField("public_ip", r.v4).Debug("Got public IP from dmsg server")
		if resp.GeoCountry != "" {
			r.geo = &GeoData{
				CountryCode: resp.GeoCountry,
				RegionCode:  resp.GeoRegion,
				Latitude:    resp.GeoLat,
				Longitude:   resp.GeoLon,
			}
			log.WithField("country", r.geo.CountryCode).Debug("Got geolocation from dmsg server")
		}
	}

	// LookupIPGeo returns one family only. Asking every session learns both, so the AR can
	// register both endpoints even over a dmsg bridge.
	if v.dmsgC != nil {
		v4FamilyIP, v6FamilyIP := v.dmsgC.LookupIPsByFamily(ctx)
		if v4FamilyIP != nil {
			r.v4, r.source = v4FamilyIP.String(), "dmsg"
		}
		if v6FamilyIP != nil {
			r.v6 = v6FamilyIP.String()
			log.WithField("public_ip_v6", r.v6).Debug("Got public IPv6 from dmsg server (Phase 2c family-aware lookup)")
		}
	}

	// No session runs over IPv6 when the dmsg servers are IPv4 only.
	if r.v6 == "" && !v.hidesAddress() {
		r.v6 = netutil.PublicIPv6()
	}

	if r.geo == nil {
		if local := LookupGeo(r.v4); local != nil {
			log.WithField("country", local.CountryCode).Debug("Got geolocation from embedded GeoIP database (fallback)")
			r.geo = local
		}
	}
	return r
}

// applyPublicIP hands a determination to the AR client and records it for
// the Overview and the network state.
func (v *Visor) applyPublicIP(arClient addrresolver.APIClient, r publicIPResult) {
	if arClient != nil {
		arClient.SetPublicIP(r.v4, r.v6)
	}
	v.geo.mu.Lock()
	if r.geo != nil {
		v.geo.data = r.geo
	}
	// The dmsg-observed address works where STUN cannot (browser visors,
	// UDP-blocked networks), so the UI shows the real IP, not a STUN label.
	if r.v4 != "" {
		v.geo.publicIP = r.v4
	}
	v.geo.mu.Unlock()
	v.netMove.notePublicIP(r)
}

func initDiscovery(ctx context.Context, v *Visor, _ *logging.Logger) error {
	// Prepare app discovery factory.
	factory := appdisc.Factory{
		Log:  v.MasterLogger().PackageLogger("app_discovery"),
		MLog: v.MasterLogger(),
	}

	conf := v.conf.Launcher

	// Prefer the HTTP service discovery URL and fall back to dmsg when the operator dropped it.
	// getHTTPClient returns a dmsg-http client for a dmsg:// URL.
	sdURL := conf.ServiceDisc
	if sdURL == "" && conf.ServiceDiscDmsg != "" {
		sdURL = conf.ServiceDiscDmsg
	}

	httpC, err := getHTTPClient(ctx, v, sdURL)
	if err != nil {
		return err
	}

	if sdURL != "" {
		factory.PK = v.conf.PK
		factory.SK = v.conf.SK
		factory.ServiceDisc = sdURL
		factory.DisplayNodeIP = conf.DisplayNodeIP
		factory.HeartbeatInterval = time.Duration(conf.HeartbeatInterval)
		factory.Client = httpC
		factory.Geo = v.serviceGeo()
		// The geo lookup is async and usually finishes after this point, so heartbeats re-read it.
		factory.GeoFunc = v.serviceGeo
		// Live getter too, so the entries follow the visor to a new network.
		factory.PublicIPFunc = v.currentPublicIP
		// Mirrors entries into the live service set that the CXO SD registration feed publishes.
		// Inert until initSDRegCXO attaches a publisher (init_sd_reg_cxo.go).
		factory.EntrySink = v.sdEntryMirror

		// Get public IP for service discovery (needed for NAT setups).
		// Try dmsg first; fall back to STUN. No HTTP geoip query.
		logger := factory.Log
		var pIP string
		lookupCtx, lookupCancel := context.WithTimeout(ctx, 10*time.Second)
		ipAddr, err := v.dmsgC.LookupIP(lookupCtx, nil)
		lookupCancel()
		if err != nil {
			logger.WithError(err).Debug("Failed to get public IP from dmsg server, trying STUN")
			// The STUN wait is bounded so slow STUN at boot cannot block discovery and the launcher.
			select {
			case <-v.stun.ready:
			case <-time.After(20 * time.Second):
				logger.Warn("STUN not ready within 20s; service discovery proceeding without a STUN-derived public IP")
			case <-ctx.Done():
				return ctx.Err()
			}
			if ip := v.stunPublicIP(); ip != "" {
				pIP = ip
				logger.WithField("public_ip", pIP).Debug("Got public IP from STUN for service discovery")
			} else {
				logger.Warn("Failed to determine public IP for service discovery from dmsg and STUN")
			}
		} else {
			pIP = ipAddr.String()
			logger.WithField("public_ip", pIP).Debug("Got public IP from dmsg server for service discovery")
		}

		factory.ClientPublicIP = pIP
	}

	v.initLock.Lock()
	v.serviceDisc = factory
	v.initLock.Unlock()
	return nil
}

// stunRetryInterval is how often STUN is probed again after a transient failure, so SUDPH
// recovers without a visor restart.
const stunRetryInterval = 5 * time.Minute

// stunIsTransientFail reports whether a NAT type means the probe failed and is worth
// retrying. Symmetric NAT types are real topologies and are not retried.
func stunIsTransientFail(t stun.NATType) bool {
	switch t {
	case stun.NATError, stun.NATUnknown, stun.NATBlocked:
		return true
	default:
		return false
	}
}

func initStunClient(_ context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS == "js" {
		// A browser has no SUDPH, so nothing reads the STUN verdict and probing only logs warnings.
		// stun.ready must still be closed, or waiters block for the life of the visor.
		log.Debug("stun is not available in a browser; not probed")
		v.stun.readyOnce.Do(func() { close(v.stun.ready) })
		return nil
	}

	if v.hidesAddress() {
		log.Info("STUN is not used: this visor hides its address")
		v.stun.readyOnce.Do(func() { close(v.stun.ready) })
		return nil
	}

	sc := network.GetStunDetails(v.conf.StunServers, log)
	v.initLock.Lock()
	v.setStun(sc)
	v.initLock.Unlock()
	v.stun.readyOnce.Do(func() { close(v.stun.ready) })

	// A successful retry updates v.stun.client and starts the SUDPH client skipped at boot.
	if sc != nil && stunIsTransientFail(sc.NATType) {
		go v.retryStunOnTransientFail(log)
	}

	return nil
}

// retryStunOnTransientFail re-runs STUN until shutdown or a usable NAT type, then starts the
// SUDPH client. It is idle if the first probe succeeded.
func (v *Visor) retryStunOnTransientFail(log *logging.Logger) {
	ctx := v.ctx
	if ctx == nil {
		return
	}

	ticker := time.NewTicker(stunRetryInterval)
	defer ticker.Stop()

	log.Infof("STUN: scheduling background retry every %v after transient failure", stunRetryInterval)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		sc := network.GetStunDetails(v.conf.StunServers, log)
		if sc == nil || stunIsTransientFail(sc.NATType) {
			continue
		}

		// Install the new result regardless of whether SUDPH ends up usable
		// (NATSymmetric still gets recorded for telemetry / diagnostics).
		v.initLock.Lock()
		v.setStun(sc)
		v.initLock.Unlock()
		log.Infof("STUN: detection succeeded on retry, NAT type: %v, public IP: %v", sc.NATType.String(), sc.PublicIP.String())

		// Symmetric NAT means STUN worked but SUDPH won't — stop retrying.
		if sc.NATType == stun.NATSymmetric || sc.NATType == stun.NATSymmetricUDPFirewall {
			log.Warnf("SUDPH transport wont be available as visor is under %v", sc.NATType.String())
			return
		}

		if !v.advertisesReach() {
			return
		}
		// tpM.InitClient is safe to call after init.
		log.Info("STUN: lazy-starting SUDPH transport client now that STUN succeeded")
		v.tpM.InitClient(ctx, types.SUDPH, v.conf.Transport.SudphPort)
		return
	}
}

func initSudphClient(ctx context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS == "js" {
		// No UDP in a browser either; see initStcprClient.
		log.Debug("sudph transport is not available in a browser; not started")
		return nil
	}
	// SUDPH needs a resolver binding to dial or be dialed, so a visor that keeps
	// out of the resolver has none.
	if !v.advertisesReach() {
		log.Debug("sudph transport is not started: ar_transport_limit < 0")
		return nil
	}
	// A dmsg AR URL has no IP for SUDPH, so the AR client learns udp_address from /health.
	// If it is missing, BindSUDPH errors and SUDPH stays unavailable.
	if sc := v.stun.client.Load(); sc != nil {
		switch sc.NATType {
		case stun.NATSymmetric, stun.NATSymmetricUDPFirewall:
			log.Warnf("SUDPH transport wont be available as visor is under %v", sc.NATType.String())
		case stun.NATError, stun.NATUnknown, stun.NATBlocked:
			// initStunClient has scheduled a background retry that starts SUDPH if it succeeds.
			log.Warnf("SUDPH transport wont be available yet: STUN detection failed (%v); will retry in background", sc.NATType.String())
		default:
			v.tpM.InitClient(ctx, types.SUDPH, v.conf.Transport.SudphPort)
		}
	}
	return nil
}

func initStcprClient(ctx context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS == "js" {
		// A browser has no TCP. Starting stcpr would still bind a virtual port in the address
		// resolver, and peers would dial an address that nothing answers.
		log.Debug("stcpr transport is not available in a browser; not started")
		return nil
	}
	applyTCPNotSentLowat(v.conf.Transport.TCPNotSentLowat)
	v.tpM.InitClient(ctx, types.STCPR, v.conf.Transport.StcprPort)
	return nil
}

// applyTCPNotSentLowat sets transport.tcp_notsent_lowat for TCP transports
// opened from now on, with nil meaning the default.
func applyTCPNotSentLowat(n *int) {
	if n == nil {
		network.SetTCPNotSentLowat(network.DefaultTCPNotSentLowat)
		return
	}
	network.SetTCPNotSentLowat(*n)
}

// initWSClient starts WebSocket transports on the stcpr TCP port through the cmux, so the
// stcpr AR entry covers WS too. It depends on &tr, which enables the TCP demux.
func initWSClient(ctx context.Context, v *Visor, _ *logging.Logger) error {
	v.tpM.InitClient(ctx, types.WS, 0)
	return nil
}

// initWTClient starts WebTransport on its own UDP port and registers the endpoint and cert
// SHA-256 hash with the AR (BindWT) so dialers can pin it. It depends on &tr.
func initWTClient(ctx context.Context, v *Visor, _ *logging.Logger) error {
	// WT binds its OWN UDP port (it's HTTP/3-over-QUIC and can't share squic's
	// socket). wt_port PINS it for NAT-forwarding; 0 binds an ephemeral port.
	port := 0
	if v.conf.Transport != nil {
		port = v.conf.Transport.WTPort
	}
	v.tpM.InitClient(ctx, types.WT, port)
	return nil
}

// initQuicClient starts the experimental QUIC transport when a quic_port is
// configured (#2607 QUIC follow-on). Opt-in: a zero port leaves it disabled.
func initQuicClient(ctx context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS == "js" {
		// A browser has no UDP. A started QUIC client would be reported usable, and autoconnect
		// would dial it and wait out the full timeout for every public visor.
		log.Debug("quic transport is not available in a browser; not started")
		return nil
	}
	// QUIC is on by default. quic_port pins the UDP port and 0 binds an ephemeral one, which the
	// client registers with the AR (BindQUIC). QUIC does not hole punch, so no STUN gate.
	port := 0
	if v.conf.Transport != nil {
		port = v.conf.Transport.QUICPort
	}
	if port == 0 {
		log.Info("Initializing QUIC transport on an ephemeral UDP port")
	} else {
		log.Infof("Initializing QUIC transport on UDP port %d", port)
	}
	v.tpM.InitClient(ctx, types.QUIC, port)
	return nil
}

func initStcpClient(ctx context.Context, v *Visor, _ *logging.Logger) error {
	if v.conf.STCP != nil {
		v.tpM.InitClient(ctx, types.STCP, 0)
	}
	return nil
}

func initTransport(ctx context.Context, v *Visor, log *logging.Logger) error {

	managerLogger := v.MasterLogger().PackageLogger("transport_manager")

	tpdC, err := connectToTpDisc(ctx, v, managerLogger)
	if err != nil {
		err := fmt.Errorf("failed to create transport discovery client: %w", err)
		return err
	}

	// This store only keeps byte counters across a transport reconnect. History is in the bbolt
	// stats store. LogStore settings are no-ops, so warn if a config asks for file mode.
	if v.conf.Transport.LogStore.Type == visorconfig.FileLogStore {
		log.Warn("transport.log_store.type=\"file\" is deprecated; the on-disk CSV log store has been retired. " +
			"Historical bandwidth is now served from the bbolt stats store; this setting is now treated as \"memory\".")
	}
	logS := transport.InMemoryTransportLogStore()

	pTps, err := v.conf.GetPersistentTransports()
	if err != nil {
		err := fmt.Errorf("failed to get persistent transports: %w", err)
		return err
	}

	var arLimit int
	var noDirectTransports bool
	var transportCreateDeny []types.Type
	if v.conf.Transport != nil {
		arLimit = v.conf.Transport.ARTransportLimit
		noDirectTransports = v.conf.Transport.NoDirectTransports
		for _, s := range v.conf.Transport.TransportCreateDeny {
			transportCreateDeny = append(transportCreateDeny, types.NormalizeType(types.Type(s)))
		}
	}
	tpMConf := transport.ManagerConfig{
		PubKey: v.conf.PK,
		SecKey: v.conf.SK,
		// GetAllTransports reads the CXO snapshot first and falls back to HTTP, which saves bulk
		// round-trips. Per-edge lookups stay on HTTP.
		DiscoveryClient:           wrapDiscoveryClientWithCXO(tpdC, v),
		LogStore:                  logS,
		PersistentTransportsCache: pTps,
		Version:                   buildinfo.Version(),
		ARTransportLimit:          arLimit,
		NoDirectTransports:        noDirectTransports,
		TransportCreateDeny:       transportCreateDeny,
	}

	// todo: pass down configuration?
	var table stcp.PKTable
	var listenAddr string
	if v.conf.STCP != nil {
		table = stcp.NewTable(v.conf.STCP.PKTable)
		listenAddr = v.conf.STCP.ListeningAddress
	}
	v.stcpTable = table
	// Static WS peers (transport.ws_table) pin PK to wss URL so no AR lookup is needed.
	// It may be nil.
	var wsTable stcp.PKTable
	if v.conf.Transport != nil && len(v.conf.Transport.WSTable) > 0 {
		wsTable = stcp.NewTable(v.conf.Transport.WSTable)
	}
	// Static WT peers (transport.wt_table) pin PK to URL and cert hash so no AR lookup is
	// needed. It may be nil.
	var wtTable network.WTTable
	if v.conf.Transport != nil && len(v.conf.Transport.WTTable) > 0 {
		entries := make(map[cipher.PubKey]network.WTEntry, len(v.conf.Transport.WTTable))
		for pk, p := range v.conf.Transport.WTTable {
			entries[pk] = network.WTEntry{URL: p.URL, CertHash: p.CertHash}
		}
		wtTable = network.NewWTTable(entries)
	}
	// Static QUIC peers (transport.quic_table): pin PK → UDP "host:port" so a QUIC
	// transport dials with no AR lookup (the QUIC analog of skywire-tcp's pk_table).
	var quicTable stcp.PKTable
	if v.conf.Transport != nil && len(v.conf.Transport.QUICTable) > 0 {
		quicTable = stcp.NewTable(v.conf.Transport.QUICTable)
	}
	// WebRTC ICE servers are the STUN servers with the stun: scheme. The WEBRTC client starts in
	// init_dmsg because its signaling uses the dmsg client.
	iceURLs := visorcore.ICEURLs(v.conf.StunServers)
	factory := network.ClientFactory{
		PK:         v.conf.PK,
		SK:         v.conf.SK,
		ListenAddr: listenAddr,
		PKTable:    table,
		WSTable:    wsTable,
		WTTable:    wtTable,
		QUICTable:  quicTable,
		ARClient:   v.arClient,
		EB:         v.ebc,
		MLogger:    v.MasterLogger(),
		ICEURLs:    iceURLs,
		// OnExternalSTCPR notifies the public visor updater when an external
		// connection is received, validating that the visor is internet-reachable
		OnExternalSTCPR: func() {
			v.publicVisor.mu.Lock()
			updater := v.publicVisor.updater
			v.publicVisor.mu.Unlock()
			if updater != nil {
				updater.OnExternalSTCPR()
			}
		},
	}
	// stcpr and WS always share a TCP port, and transport_port also unifies QUIC and sudph
	// (docs/design/transport-port-unification.md). Set dmsg sharing before the bind.
	factory.ShareTCPWithDmsgServer = dmsgServerSharesTransportPort(v.conf)
	if runtime.GOOS == "js" {
		// A browser has no sockets of its own. stcpr and sudph get them from a host
		// bridge once one is connected (hostbridge.go), and no cmux is bound.
		v.hostBridge.sockets.log = v.hostBridgeLog()
		factory.Sockets = &v.hostBridge.sockets
		vnet.SetHost(hostBridgeHost{&v.hostBridge.sockets})
		vpn.SetHostNetwork(hostBridgeVPN{&v.hostBridge.sockets})
	} else if v.conf.Transport != nil && v.conf.Transport.TransportPort != 0 {
		port := v.conf.Transport.TransportPort
		if err := factory.EnableUnifiedUDP(port); err != nil {
			return fmt.Errorf("unified transport port (udp): %w", err)
		}
		if err := factory.EnableUnifiedTCP(port); err != nil {
			return fmt.Errorf("unified transport port (tcp): %w", err)
		}
		log.Infof("Unified transport port %d: QUIC+sudph share UDP, stcpr+WS share TCP", port)
		v.pushCloseStack("transport.unified_udp", factory.CloseUnifiedUDP)
		v.pushCloseStack("transport.unified_tcp", factory.CloseUnifiedTCP)
	} else {
		stcprPort := 0
		if v.conf.Transport != nil {
			stcprPort = v.conf.Transport.StcprPort
		}
		if err := factory.EnableDefaultTCPDemux(stcprPort); err != nil {
			return fmt.Errorf("default tcp cmux (stcpr+ws): %w", err)
		}
		log.Info("stcpr + WS share the stcpr TCP port (cmux) — this visor is reachable over WebSocket")
		v.pushCloseStack("transport.tcp_cmux", factory.CloseUnifiedTCP)
	}
	if lis := factory.DmsgSharedListener(); lis != nil {
		v.dmsgSharedLis = lis
		v.dmsgFactory = &factory
		log.WithField("addr", lis.Addr()).
			Info("In-process dmsg server will share the visor's transport TCP port")
	}
	// No DmsgC, Serve or DialOnlyClients here. Serve runs under this visor's WaitGroup, init_dmsg
	// starts the dmsg client, and the other transport clients register from their own modules.
	tpM, err := visorcore.BuildTransportManager(context.Background(), visorcore.TransportManagerDeps{
		Log:      managerLogger,
		ARClient: v.arClient,
		EB:       v.ebc,
		Config:   &tpMConf,
		Factory:  factory,
	})
	if err != nil {
		err := fmt.Errorf("failed to start transport manager: %w", err)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is called in pushCloseStack
	wg := new(sync.WaitGroup)

	wg.Go(func() {
		tpM.Serve(ctx)
	})

	v.pushCloseStack("transport.manager", func() error {
		cancel()
		tpM.Close()
		wg.Wait()
		return nil
	})

	v.initLock.Lock()
	v.tpM = tpM
	tpM.SetHostedEntries(v.hostedEntries)
	v.initLock.Unlock()
	tpM.SetInboundGate(v.inboundGate)
	go runPressureLoop(ctx, v, log)

	// AR self-refresh: polls AR for our own STCPR / SUDPH bind state and
	// caches it so ARSelfInfo answers the CLI from memory.
	go v.arSelfRefreshLoop(ctx, log)

	return nil
}

func initTransportSetup(ctx context.Context, v *Visor, log *logging.Logger) error {
	ctx, cancel := context.WithCancel(ctx) //nolint:gosec // cancel is called in pushCloseStack
	// To remove the block set by NewTransportListener if dmsg is not initialized
	go func() {
		ts, err := ts.NewTransportListener(ctx, v.conf.PK, v.conf.EffectiveTransportSetupPKs(), v.dmsgC, v.tpM, v.MasterLogger())
		if err != nil {
			log.Warn(err)
			cancel()
		}
		select {
		case <-ctx.Done():
		default:
			go ts.Serve(ctx)
		}
	}()

	// waiting for at least one transport to initialize
	<-v.tpM.Ready()

	v.pushCloseStack("transport_setup.rpc", func() error {
		cancel()
		return nil
	})
	return nil
}

func initEmbeddedTPS(ctx context.Context, v *Visor, log *logging.Logger) error {
	tpsSK := v.conf.Transport.TPSetupSK
	if tpsSK == nil || *tpsSK == (cipher.SecKey{}) {
		log.Debug("No embedded TPS configured (tps_sk empty), skipping")
		return nil
	}

	tpsPK, err := tpsSK.PubKey()
	if err != nil {
		return fmt.Errorf("invalid tps_sk: %w", err)
	}
	log.WithField("tps_pk", tpsPK).Info("Starting embedded Transport Setup Node")

	// MinSessions defaults to the visor's sessions_count. 0 means connect to every dmsg server
	// and never reap, which does not scale. tps_dmsg.min_sessions overrides it.
	minSessions := 0
	if v.conf.Dmsg != nil {
		minSessions = v.conf.Dmsg.SessionsCount
	}
	serverType := ""
	if tpsDmsgConf := v.conf.Transport.TPSDmsg; tpsDmsgConf != nil {
		minSessions = tpsDmsgConf.MinSessions
		serverType = tpsDmsgConf.ServerType
	}
	dmsgConf := &dmsg.Config{
		MinSessions:          minSessions,
		ConnectedServersType: serverType,
		OnlyServers:          dmsgc.OnlyServers(v.conf.Dmsg.Primary()),
		Protocol:             v.conf.Dmsg.Protocol,
	}
	dmsgConf.ClientType = "tps"
	log.WithField("min_sessions", minSessions).WithField("server_type", serverType).Debug("TPS dmsg config")

	// Resolve discovery URL: prefer HTTP, fall back to dmsghttp.
	tpsDiscURL := v.conf.Dmsg.Discovery
	if tpsDiscURL == "" && v.conf.Dmsg.DiscoveryDmsg != "" {
		tpsDiscURL = v.conf.Dmsg.DiscoveryDmsg
	}
	tpsHTTP, err := getHTTPClient(ctx, v, tpsDiscURL)
	if err != nil {
		return fmt.Errorf("embedded TPS: %w", err)
	}
	tpsDisc := dmsgdisc.NewHTTP(tpsDiscURL, tpsHTTP, v.MasterLogger().PackageLogger("embedded_tps:disc"))
	tpsDmsgC := dmsg.NewClient(tpsPK, *tpsSK, tpsDisc, dmsgConf)
	tpsDmsgC.SetLogger(v.MasterLogger().PackageLogger("embedded_tps:dmsg"))

	go tpsDmsgC.Serve(ctx)

	select {
	case <-tpsDmsgC.Ready():
		log.Info("Embedded TPS dmsg client connected")
	case <-ctx.Done():
		return fmt.Errorf("context canceled waiting for TPS dmsg client")
	}
	// Seed service PKs before the dmsgfirst swap, or the dmsgdisc lookup recurses through the
	// disc client and overflows the stack.
	v.seedDmsgServiceEntries(tpsDmsgC, log)
	// The dmsgfirst upgrade keeps TPS discovery refresh off plain HTTP when dmsgDC was not ready
	// at construction. The primary path uses v.dmsgDC (see initDmsg).
	v.initLock.Lock()
	primary := v.dmsgDC
	v.initLock.Unlock()
	upgradeDmsgDiscToDmsgOnly(tpsDmsgC, primary, v.conf.Dmsg, log)

	v.initLock.Lock()
	v.embeddedTPS = &embeddedTPS{
		dmsgC: tpsDmsgC,
		pk:    tpsPK,
		log:   log,
	}
	v.initLock.Unlock()

	// Start the embedded TPS server to accept incoming requests from remote visors
	go func() {
		if err := v.embeddedTPS.Serve(ctx); err != nil {
			if ctx.Err() == nil {
				log.WithError(err).Error("Embedded TPS server error")
			}
		}
	}()

	v.pushCloseStack("embedded_tps", func() error {
		return tpsDmsgC.Close()
	})
	return nil
}

func initPublicAutoconnect(ctx context.Context, v *Visor, log *logging.Logger) error {
	initDmsgServerTransports(ctx, v, log)
	if !v.conf.Transport.PublicAutoconnect {
		return nil
	}
	return v.startPublicAutoconnectInternal(ctx, log)
}

// startPublicAutoconnectInternal starts the public autoconnect goroutine.
// Called both at init time and when starting via API.
func (v *Visor) startPublicAutoconnectInternal(ctx context.Context, log *logging.Logger) error {
	v.autoconnect.mu.Lock()
	defer v.autoconnect.mu.Unlock()

	if v.autoconnect.running {
		return nil // already running
	}

	// The autoconnect client is dmsg-HTTP, so a clearnet SD URL fails as an invalid public key.
	// Take whichever field holds the dmsg URL, with no plain HTTP fallback.
	serviceDisc := v.conf.Launcher.ServiceDiscDmsg
	if serviceDisc == "" {
		serviceDisc = v.conf.Launcher.ServiceDisc
	}
	if serviceDisc == "" {
		log.Debug("service discovery not configured (no dmsg URL); skipping public autoconnect")
		return nil
	}

	// TODO refactor updatedisc to split connecting to services from advertising one, since this
	// config needs fields such as port that connecting does not use.
	conf := servicedisc.Config{
		Type:          servicedisc.ServiceTypeVisor,
		PK:            v.conf.PK,
		SK:            v.conf.SK,
		Port:          uint16(0),
		DiscAddr:      serviceDisc,
		DisplayNodeIP: v.conf.Launcher.DisplayNodeIP,
		Geo:           v.serviceGeo(),
		GeoFunc:       v.serviceGeo, // live: heartbeats re-read geo once the async lookup completes
		PublicIPFunc:  v.currentPublicIP,
	}
	// only needed for dmsghttp
	pIP, err := getPublicIP(v, serviceDisc)
	if err != nil {
		return err
	}
	// serviceDisc.Client is typed `any` (it is net/http-free on the appdisc
	// struct so appdisc compiles under TinyGo); recover the *http.Client here.
	httpClient, _ := v.serviceDisc.Client.(*http.Client)
	// 0 means every public visor. The count only limits the HTTP discovery fallback, used when
	// the CXO snapshot has no public visors, as in a browser.
	connector := MakeConnector(conf, 0, v.tpM, v.dmsgC, httpClient, pIP, log, v.MasterLogger())

	cctx, cancel := context.WithCancel(ctx) //nolint:gosec // cancel stored in v.autoconnect.cancel, called in pushCloseStack
	v.autoconnect.cancel = cancel
	v.autoconnect.running = true

	v.pushCloseStack("public_autoconnect", func() error {
		v.autoconnect.mu.Lock()
		defer v.autoconnect.mu.Unlock()
		if v.autoconnect.cancel != nil {
			v.autoconnect.cancel()
			v.autoconnect.cancel = nil
		}
		v.autoconnect.running = false
		return nil
	})

	go connector.Run(cctx, v) //nolint:errcheck

	return nil
}

// StartPublicAutoconnect starts public autoconnect if not already running.
func (v *Visor) StartPublicAutoconnect() error {
	log := v.MasterLogger().PackageLogger("public_autoconnect")
	return v.startPublicAutoconnectInternal(context.Background(), log)
}

// StopPublicAutoconnect stops public autoconnect if running.
func (v *Visor) StopPublicAutoconnect() error {
	v.autoconnect.mu.Lock()
	defer v.autoconnect.mu.Unlock()

	if !v.autoconnect.running {
		return nil // not running
	}

	if v.autoconnect.cancel != nil {
		v.autoconnect.cancel()
		v.autoconnect.cancel = nil
	}
	v.autoconnect.running = false
	return nil
}

// PublicAutoconnectRunning returns whether public autoconnect is running.
func (v *Visor) PublicAutoconnectRunning() bool {
	v.autoconnect.mu.Lock()
	defer v.autoconnect.mu.Unlock()
	return v.autoconnect.running
}

// advertise this visor as public in service discovery
// this service is not considered critical and always returns true
func initPublicVisor(_ context.Context, v *Visor, log *logging.Logger) error { //nolint:revive
	// Always deregister stale entries, in case the visor crashed while public.
	v.serviceDisc.VisorUpdater(0).Stop()

	v.pushCloseStack("public visor updater", func() error {
		v.publicVisor.applyMu.Lock()
		defer v.publicVisor.applyMu.Unlock()
		v.publicVisor.ready.Store(false)
		v.publicVisorStop()
		return nil
	})
	v.publicVisor.ready.Store(true)
	v.publicVisorApply()
	return nil
}

// publicVisorApply registers this visor in the service discovery or removes it, as
// is_public says. Before initPublicVisor ran it does nothing.
func (v *Visor) publicVisorApply() {
	v.publicVisor.applyMu.Lock()
	defer v.publicVisor.applyMu.Unlock()
	if !v.publicVisor.ready.Load() {
		return
	}
	v.publicVisor.mu.Lock()
	running := v.publicVisor.updater != nil
	v.publicVisor.mu.Unlock()
	if public := v.GetIsPublic(); public && !running {
		v.publicVisorStart()
	} else if !public && running {
		v.publicVisorStop()
	}
}

func (v *Visor) publicVisorStop() {
	v.publicVisor.mu.Lock()
	updater := v.publicVisor.updater
	v.publicVisor.updater = nil
	v.publicVisor.mu.Unlock()
	if updater != nil {
		updater.Stop()
	}
}

func (v *Visor) publicVisorStart() {
	logger := v.MasterLogger().PackageLogger("public_visor")

	stcpr, ok := v.tpM.Stcpr()
	if !ok {
		logger.Warn("No stcpr client found, stopping")
		return
	}
	addr, err := stcpr.LocalAddr()
	if err != nil {
		logger.Warn("Failed to get STCPR local addr")
		return
	}
	port, err := netutil.ExtractPort(addr)
	if err != nil {
		logger.Warn("Failed to get STCPR port")
		return
	}

	// Get public visor config for validation settings
	var registrationTimeout time.Duration
	var maxTransports int
	if pvConf := v.conf.PublicVisorConfig; pvConf != nil {
		registrationTimeout = time.Duration(pvConf.RegistrationTimeout)
		maxTransports = pvConf.MaxTransports
	}

	// Create public visor updater with validation logic
	publicUpdater := v.serviceDisc.PublicVisorUpdater(
		port,
		registrationTimeout,
		maxTransports,
		func() int {
			// The drain cap counts distinct peers, so several transport types to one peer count once.
			seen := make(map[cipher.PubKey]struct{})
			v.tpM.WalkTransports(func(mt *transport.ManagedTransport) bool {
				seen[mt.Remote()] = struct{}{}
				return true
			})
			return len(seen)
		},
	)

	if publicUpdater == nil {
		logger.Warn("Failed to create public visor updater")
		return
	}

	// Store the updater so the OnExternalSTCPR callback can access it
	v.publicVisor.mu.Lock()
	v.publicVisor.updater = publicUpdater
	v.publicVisor.mu.Unlock()

	publicUpdater.Start()

	v.log.Debugf("Sent request to register visor as public")
}

func initEnsureVisorIsTransportable(ctx context.Context, v *Visor, log *logging.Logger) error {
	const tickDuration = 5 * time.Minute
	ticker := time.NewTicker(tickDuration)

	// Perform transportability check logic - only DMSG is required
	performCheck := func(tries int) int {
		dmsgOK := tryTransport(v, "dmsg", log)

		if dmsgOK {
			v.isServicesHealthy.set()
			v.isTransportabilityHealthy.set()
			if tries > 0 {
				log.Info("Visor is now transportable (recovered)")
			} else {
				log.Debug("Visor transportability check passed")
			}
			tries = 0
			ticker.Reset(tickDuration)
		} else {
			v.isServicesHealthy.unset()
			v.isTransportabilityHealthy.unset()
			tries++
			log.WithField("tries", tries).WithField("dmsg_ok", dmsgOK).
				Warn("Visor transportability check failed")
			ticker.Reset(time.Minute)
		}

		if tries >= 3 {
			log.Warn("Visor is not transportable after 3 failed attempts — will keep retrying")
			// Do not shut down on transient dmsg issues. The self-transport test does not show health.
			tries = 0
			ticker.Reset(5 * time.Minute) // Back off to 5 minutes
		}

		return tries
	}

	go func() {
		// Wait 1 minute after startup before first check
		time.Sleep(time.Minute)
		tries := 0

		// Perform first check immediately after initial delay
		tries = performCheck(tries)
		if tries == -1 {
			return // Shutdown triggered
		}

		// Continue periodic checks
		for range ticker.C {
			tries = performCheck(tries)
			if tries == -1 {
				return // Shutdown triggered
			}
		}
	}()
	v.pushCloseStack("transportable", func() error {
		ticker.Stop()
		return nil
	})

	return nil
}

func tryTransport(v *Visor, tpType string, log *logging.Logger) bool {
	tp, err := v.AddTransport(v.conf.PK, tpType, 0, "", false, false)
	if err != nil {
		log.WithError(err).WithField("type", tpType).Warn("Failed to create self-transport")
		return false
	}

	err = v.RemoveTransport(tp.ID)
	if err != nil {
		log.WithError(err).WithField("type", tpType).Warn("Failed to remove self-transport")
	}
	return true
}

// nolint: gocyclo
//
//gocyclo:ignore
func initEnsureTPDConcurrency(ctx context.Context, v *Visor, log *logging.Logger) error {
	// Run immediate reconciliation on startup (no delay)
	// This ensures stale TPD entries from previous runs are cleaned up quickly
	go func() {
		reconcileTPDWithRetry(ctx, v, log)
	}()

	// Run periodic reconciliation every 5 minutes
	// At scale (3000+ visors), more frequent intervals create too much TPD load
	const tickDuration = 5 * time.Minute
	ticker := time.NewTicker(tickDuration)
	go func() {
		for range ticker.C {
			reconcileTPDWithRetry(ctx, v, log)
		}
	}()

	v.pushCloseStack("tpd_concurrency", func() error {
		ticker.Stop()
		return nil
	})
	return nil
}

// reconcileTPDWithRetry retries TPD reconciliation until success
// This is critical because routing breaks completely if TPD data is stale
func reconcileTPDWithRetry(ctx context.Context, v *Visor, log *logging.Logger) {
	attempt := 0
	maxBackoff := 5 * time.Minute

	for {
		attempt++
		if err := reconcileTPD(ctx, v, log); err != nil {
			// Calculate exponential backoff: 10s, 20s, 40s, 80s, 160s, capped at 5min
			//nolint:gosec
			backoff := min(time.Duration(10*(1<<uint(attempt-1)))*time.Second, maxBackoff)

			log.WithError(err).Warnf("TPD reconciliation failed (attempt %d), retrying in %v", attempt, backoff)

			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				continue
			}
		} else {
			if attempt > 1 {
				log.Infof("TPD reconciliation succeeded after %d attempts", attempt)
			}
			return
		}
	}
}

func reconcileTPD(ctx context.Context, v *Visor, log *logging.Logger) error {
	// With CXO publishing, TPD reconciles from the snapshot. Do not add an HTTP backstop, which
	// only deletes entries and would hide a stalled publisher. Non-CXO visors use HTTP below.
	if v.tpM != nil && v.tpM.TPDLeafPublisherSet() {
		return nil
	}

	// Query TPD with retry logic
	var entries []*transport.Entry
	var err error
	for retries := range 3 {
		entries, err = v.DiscoverTransportsByPK(v.conf.PK)
		if err == nil {
			break
		}

		// Check if it's an HTTPError with a 4xx status code
		if httpErr, ok := errors.AsType[*httputil.HTTPError](err); ok {
			// Don't retry on 4xx errors (client errors) - these are expected
			// For example, 404 means no transports found, which is normal
			if httpErr.Status >= 400 && httpErr.Status < 500 {
				log.WithError(err).Debug("TPD query returned client error (4xx), not retrying")
				err = nil // Treat 4xx as success (no transports to reconcile)
				break
			}
		}

		// Retry on 5xx errors and connection failures
		if retries < 2 {
			backoff := time.Duration(retries+1) * 2 * time.Second
			log.WithError(err).Warnf("Failed to query TPD (attempt %d/3), retrying in %v", retries+1, backoff)
			time.Sleep(backoff)
		}
	}
	if err != nil {
		v.isServicesHealthy.unset()
		return fmt.Errorf("failed to query TPD after retries: %w", err)
	}

	v.isServicesHealthy.set()

	// Build map of TPD entries (non-loopback only)
	var tpdIDs []uuid.UUID
	for _, e := range entries {
		if e.Edges[0] != e.Edges[1] {
			tpdIDs = append(tpdIDs, e.ID)
		}
	}

	// Get local transports (non-loopback only)
	transports, err := v.Transports(nil, nil, false)
	if err != nil {
		return fmt.Errorf("failed to get local transports: %w", err)
	}

	var localIDs []uuid.UUID
	for _, t := range transports {
		if t.Local != t.Remote {
			localIDs = append(localIDs, t.ID)
		}
	}

	// Sets avoid a quadratic loop on visors with about 1000 transports.
	localSet := make(map[uuid.UUID]struct{}, len(localIDs))
	for _, id := range localIDs {
		localSet[id] = struct{}{}
	}
	tpdSet := make(map[uuid.UUID]struct{}, len(tpdIDs))
	for _, id := range tpdIDs {
		tpdSet[id] = struct{}{}
	}

	// Stale: in TPD but not local. These get deleted below.
	var staleIDs []uuid.UUID
	for _, tpdID := range tpdIDs {
		if _, ok := localSet[tpdID]; !ok {
			staleIDs = append(staleIDs, tpdID)
		}
	}

	// Missing means local but not in TPD, so the published set did not take.
	var missing int
	for _, localID := range localIDs {
		if _, ok := tpdSet[localID]; !ok {
			missing++
		}
	}
	if missing > 0 && len(localIDs) > 0 {
		log.WithField("missing", missing).
			WithField("local", len(localIDs)).
			WithField("reflected", len(localIDs)-missing).
			Warn("Transports published locally are not reflected in TPD")
	}

	// Remove stale entries from TPD using batch delete
	if len(staleIDs) > 0 {
		log.Infof("Removing %d stale transports from TPD (batch)", len(staleIDs))

		var tpdC transport.DiscoveryClient
		for retries := range 3 {
			tpdC, err = connectToTpDisc(ctx, v, log)
			if err == nil {
				break
			}
			if retries < 2 {
				backoff := time.Duration(retries+1) * 2 * time.Second
				log.WithError(err).Warnf("Failed to connect to TPD (attempt %d/3), retrying in %v", retries+1, backoff)
				time.Sleep(backoff)
			}
		}
		if err != nil {
			return fmt.Errorf("failed to connect to TPD after retries: %w", err)
		}

		var deleted int
		var deleteErr error
		for retries := range 3 {
			deleted, deleteErr = tpdC.DeleteTransports(ctx, staleIDs)
			if deleteErr == nil {
				log.Infof("Removed %d/%d stale transports from TPD", deleted, len(staleIDs))
				break
			}
			if retries < 2 {
				backoff := time.Duration(retries+1) * 2 * time.Second
				log.WithError(deleteErr).Warnf("Batch delete failed (attempt %d/3), retrying in %v", retries+1, backoff)
				time.Sleep(backoff)
			}
		}
		if deleteErr != nil {
			log.WithError(deleteErr).Warnf("Failed to remove stale transports after retries")
		}
	}

	return nil
}

func connectToTpDisc(ctx context.Context, v *Visor, log *logging.Logger) (transport.DiscoveryClient, error) {
	const (
		initBO = 1 * time.Second
		maxBO  = 10 * time.Second
		tries  = 0
		factor = 1
		// tpdDmsgReadyWait caps how long boot waits for dmsg before trying transport discovery.
		tpdDmsgReadyWait = 60 * time.Second
		// tpdBootWait caps how long boot tries to reach transport discovery before going on without
		// it.
		tpdBootWait = 30 * time.Second
		// tpdDeferredRetry is how often the background connector retries once
		// boot has moved on.
		tpdDeferredRetry = 10 * time.Second
	)

	conf := v.conf.Transport

	pIP, err := getPublicIP(v, conf.AddressResolver)
	if err != nil {
		return nil, err
	}

	// Prefer the dmsg URL and use plain HTTP only if there is none. There is no fallback between
	// them, since an empty HTTP URL resolved to localhost and hung boot.
	tpdURL := conf.DiscoveryDmsg
	if tpdURL == "" {
		tpdURL = conf.Discovery
	}
	if tpdURL == "" {
		return nil, errors.New("no transport discovery configured: both Transport.Discovery and Transport.DiscoveryDmsg are empty")
	}

	// For a dmsg TPD, wait (bounded) for dmsg sessions to be ready so the first
	// request does not fail before any session exists.
	if conf.DiscoveryDmsg != "" && v.dmsgC != nil {
		select {
		case <-v.dmsgC.Ready():
		case <-time.After(tpdDmsgReadyWait):
			log.Warn("dmsg not ready within timeout for transport discovery; attempting anyway")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	httpC, err := getHTTPClient(ctx, v, tpdURL)
	if err != nil {
		return nil, err
	}

	connect := func(context.Context) (transport.DiscoveryClient, error) {
		return tpdclient.NewHTTP(tpdURL, v.conf.PK, v.conf.SK, httpC, pIP, v.MasterLogger())
	}

	// A TPD this visor hosts is reachable only after the transport module, so
	// waiting for it here only delays the boot.
	if tpdPK := dmsgboot.PKFromDmsgURL(tpdURL); tpdPK == v.conf.PK || v.hostsOwnKeyService(tpdPK) {
		return transport.NewDeferredDiscoveryClient(v.ctx, log, tpdDeferredRetry, connect), nil
	}

	// One bounded attempt at boot, so a reachable TPD is connected before the manager starts.
	tpdCRetrier := netutil.NewRetrier(log, initBO, maxBO, tries, factor)
	bootCtx, cancelBoot := context.WithTimeout(ctx, tpdBootWait)
	defer cancelBoot()

	var tpdC transport.DiscoveryClient
	retryFunc := func() error {
		var err error
		tpdC, err = connect(bootCtx)
		if err != nil {
			log.WithError(err).Debug("Transport discovery not reachable yet, retrying...")
			return err
		}
		return nil
	}

	if err := tpdCRetrier.Do(bootCtx, retryFunc); err == nil {
		return tpdC, nil
	}

	// Boot must not wait on TPD. This module gates RPC, launcher and router, and a wedged visor
	// next to TPD takes TPD down with it. Connect in the background instead.
	log.WithField("tpd", tpdURL).
		Warn("Transport discovery unreachable at boot; continuing without it and connecting in the background")
	return transport.NewDeferredDiscoveryClient(v.ctx, log, tpdDeferredRetry, connect), nil
}

// newV6ForcedHTTPClient returns a client that dials only tcp6, so a plain HTTP AR captures
// the visor's v6 address (#1525 Phase 2b). Without v6 the AR client stays v4 only.
func newV6ForcedHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _ string, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp6", addr)
		},
	}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

// dmsgServerSharesTransportPort reports whether the in-process dmsg server uses the
// transport TCP port, which needs it enabled, on the visor key and with no local_address.
func dmsgServerSharesTransportPort(conf *visorconfig.V1) bool {
	if conf == nil || conf.Dmsg == nil || conf.Dmsg.Server == nil {
		return false
	}
	s := conf.Dmsg.Server
	return s.Enabled && s.ConfigPath == "" && s.LocalAddress == ""
}
