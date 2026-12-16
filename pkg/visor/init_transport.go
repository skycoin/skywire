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

	// Address resolver is dmsg-only — plain HTTP to the AR is no longer
	// supported. The dmsg URL lives in AddressResolverDmsg (legacy dual configs)
	// or AddressResolver (dmsg-only default, which stores the dmsg:// URL there).
	// getHTTPClient rejects a non-dmsg URL, so a clearnet AR fails loud.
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

	// Construct the AR client immediately with an EMPTY public IP. Determining
	// the visor's public IP needs a dmsg LookupIPGeo and/or a STUN probe that
	// can take tens of seconds when dmsg is slow at boot. ar is a transitive
	// dependency of the RPC (cli → tr → ar), and the init module runner has no
	// per-module timeout — so doing that lookup synchronously here wedges the
	// visor's entire control plane until dmsg/STUN answer. Instead push the IP
	// in asynchronously via SetPublicIP (see resolvePublicIPForAR); BindSTCPR
	// waits for it (bounded, off the RPC critical path), so registrations still
	// carry the public IP while the RPC binds promptly.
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

	// Deliberately decoupled from the init ctx: resolvePublicIPForAR uses the
	// visor's long-lived v.ctx, since the init ctx is canceled once this
	// function returns and would kill the background lookup prematurely.
	go v.resolvePublicIPForAR(arClient, log) //nolint:gosec // G118: intentional — uses v.ctx, not the request-scoped init ctx (which is canceled when init returns)

	return nil
}

// resolvePublicIPForAR determines the visor's public IP(s) and geolocation
// and pushes the result into the AR client. It runs in the background, off
// the ar→tr→cli(RPC) init critical path, so the slow lookup never delays the
// control plane. SetPublicIP is always called (even with empty values) so the
// bind path's bounded wait is released the moment the determination
// concludes. networkMoved runs the same lookup again after a network change.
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

// lookupPublicIP asks a connected dmsg-server for the visor's public IP and
// geolocation, falling back to STUN, then learns both families from the
// connected dmsg sessions (#1525 Phase 2c).
func (v *Visor) lookupPublicIP(ctx context.Context, log *logging.Logger) publicIPResult {
	var r publicIPResult
	// LookupIPGeo asks the server to fold in the geoip data using its own
	// embedded MaxMind DB so the visor doesn't need an HTTP round-trip to the
	// geoip service. Older dmsg-servers without the geo lookup hook return
	// GeoCountry="" — we fall back to the visor's own embedded LookupGeo in
	// that case. STUN is the last-resort path when dmsg can't answer.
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

	// The legacy LookupIPGeo above returns a single family (whichever
	// session it picked first). Asking every connected session for the
	// visor's source IP learns both, so the AR can register both family
	// endpoints even when reached via a dmsg bridge. A v4-only visor leaves
	// v6 empty.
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

	// Prefer the HTTP service-discovery URL; fall back to the dmsg URL when the
	// operator dropped the HTTP one (dmsg-only). getHTTPClient returns the
	// dmsg-http client for a dmsg:// URL, so the autoconnector still fetches
	// public visors over dmsg. Same http-or-dmsg selection as route-finder/AR.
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
		// Live getter: the geoip lookup (resolvePublicIPForAR) runs async and
		// usually finishes AFTER this point, so the snapshot above is nil for the
		// race-losers. GeoFunc lets each heartbeat re-read the current geo.
		factory.GeoFunc = v.serviceGeo
		// Live getter too, so the entries follow the visor to a new network.
		factory.PublicIPFunc = v.currentPublicIP
		// Mirror every entry these clients register onto the visor's live
		// service set, which the SD-registration-over-CXO feed publishes.
		// Inert until initSDRegCXO attaches a publisher. See
		// init_sd_reg_cxo.go.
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
			// Bound the STUN wait — an unbounded <-v.stun.ready blocks the
			// discovery module (and the launcher that depends on it) whenever
			// STUN is slow at boot, the same wedge class as the AR path.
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

// stunRetryInterval is how often to retry STUN detection after the initial
// probe failed with a transient error (NATError / NATUnknown / NATBlocked).
// These results usually mean STUN servers were unreachable at the moment of
// the probe — DNS hiccup, transient UDP egress drop, packet loss spike, or
// the configured STUN servers being briefly down. A periodic retry recovers
// SUDPH for visors whose network became healthy after boot, instead of
// requiring a full visor restart.
const stunRetryInterval = 5 * time.Minute

// stunIsTransientFail reports whether a NAT type indicates a probe-side
// failure (worth retrying) rather than a genuine NAT topology that blocks
// SUDPH (NATSymmetric, NATSymmetricUDPFirewall — those don't retry).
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
		// STUN is UDP, and the only consumer of its verdict is SUDPH, which a
		// browser does not start either. Probing anyway logs a "UDP blocked or
		// STUN server unreachable" warning per configured server, every time,
		// for a NAT classification nothing will read.
		//
		// stun.ready still has to be closed: anything waiting on the STUN
		// verdict would otherwise block for the life of the visor.
		log.Debug("stun is not available in a browser; not probed")
		v.stun.readyOnce.Do(func() { close(v.stun.ready) })
		return nil
	}

	sc := network.GetStunDetails(v.conf.StunServers, log)
	v.initLock.Lock()
	v.setStun(sc)
	v.initLock.Unlock()
	v.stun.readyOnce.Do(func() { close(v.stun.ready) })

	// If the initial probe failed transiently, schedule a background retry.
	// On first successful probe the goroutine updates v.stun.client and
	// lazily starts the SUDPH client (which initSudphClient skipped at boot).
	if sc != nil && stunIsTransientFail(sc.NATType) {
		go v.retryStunOnTransientFail(log)
	}

	return nil
}

// retryStunOnTransientFail periodically re-runs STUN detection until either
// the visor shuts down or a probe returns a usable NAT type. On success it
// installs the new StunDetails and starts the SUDPH transport client. Idle
// when the initial probe was already successful.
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
		// Lazy-start SUDPH now that STUN has classified a usable NAT.
		// Mirrors the default branch of initSudphClient. tpM.InitClient is
		// safe to call post-init: it locks, registers the client, runs it.
		log.Info("STUN: lazy-starting SUDPH transport client now that STUN succeeded")
		v.sudphStart(ctx, log)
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
	// Previously this short-circuited when AR was reached via dmsg
	// because the dmsg URL host is a PK with no IP for SUDPH. The AR
	// client now learns AR's public UDP address from /health
	// (udp_address); when that field is missing, BindSUDPH returns a
	// clear error and SUDPH simply stays unavailable for this AR. No
	// reason to hard-skip up front.
	if sc := v.stun.client.Load(); sc != nil {
		switch sc.NATType {
		case stun.NATSymmetric, stun.NATSymmetricUDPFirewall:
			log.Warnf("SUDPH transport wont be available as visor is under %v", sc.NATType.String())
		case stun.NATError, stun.NATUnknown, stun.NATBlocked:
			// Initial STUN probe failed transiently — initStunClient has
			// scheduled a background retry that will lazy-start SUDPH if
			// detection later succeeds.
			log.Warnf("SUDPH transport wont be available yet: STUN detection failed (%v); will retry in background", sc.NATType.String())
		default:
			v.sudphStart(ctx, log)
		}
	}
	return nil
}

// sudphStart starts the sudph client. A visor that is not public and does not
// autoconnect defers it to its first sudph dial instead: a bound client lists
// the visor for every autoconnecting visor's sudph phase, and on a phone the
// transports they open keep the radio awake (skywire-specs 25, phase 3).
func (v *Visor) sudphStart(ctx context.Context, log *logging.Logger) {
	if !v.conf.Public && !v.conf.Transport.PublicAutoconnect {
		log.Info("sudph transport client starts on the first sudph dial, as this visor does not autoconnect")
		v.tpM.ClientDeferToDial(ctx, types.SUDPH, v.conf.Transport.SudphPort)
		return
	}
	v.tpM.InitClient(ctx, types.SUDPH, v.conf.Transport.SudphPort)
}

func initStcprClient(ctx context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS == "js" {
		// A browser has no TCP: it can neither accept nor dial stcpr. Starting
		// the client here would still "listen" — on a port of the page's
		// virtual network — and BIND that port in the address resolver, so
		// every peer that looked the visor up dialed a public IP:port nothing
		// answers at. The browser visor advertises nothing; its peers reach
		// it over the transports it opens (ws/wt/webrtc).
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

// initWSClient starts the WebSocket transport server. WS has no dedicated
// listener of its own: it serves over the stcpr+WS TCP cmux — the shared WS
// virtual listener wired by EnableDefaultTCPDemux / EnableUnifiedTCP in
// initTransport — so every visor accepts WebSocket transports on its stcpr TCP
// port with no extra port and no config. This is what lets a browser (wasm)
// visor — which can only dial WS/WT/WebRTC — reach any public visor over WS.
//
// Because WS rides the stcpr socket, the visor's existing stcpr
// address-resolver registration already advertises the right IP:port for WS
// dials; no separate WS registration is needed. The wasm autoconnect resolves a
// peer's IP via the AR's stcpr entry and dials ws://host:<stcpr-port>/, which
// the cmux peeks and routes to this WS server.
//
// Depends on &tr (initTransport), which always enables the TCP demux, so
// v.tpM and the cmux's WS listener both exist by the time this runs.
func initWSClient(ctx context.Context, v *Visor, _ *logging.Logger) error {
	v.tpM.InitClient(ctx, types.WS, 0)
	return nil
}

// initWTClient starts the WebTransport server. WT is a QUIC/HTTP3 carrier with a
// self-signed cert (no CA): the server binds its own UDP port, generates a cert,
// and registers BOTH the endpoint and the cert's SHA-256 hash with the address
// resolver (BindWT) so a dialing peer — especially a browser, which can only
// reach a visor over WS/WT/WebRTC — can discover the endpoint and pin the cert.
// Like quic it binds an ephemeral UDP port (registered with the AR, survives
// restarts via re-register); a fixed firewall port can be pinned later.
// Depends on &tr so v.tpM and the AR client both exist.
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
		// A browser has no UDP, so QUIC cannot dial and cannot bind. Started
		// anyway it registers as a carrier, IsKnownNetwork reports it usable, and
		// autoconnect spends a whole phase dialing squicr to every public visor
		// — each attempt waiting out its full timeout before failing with
		// "timeout: no recent network activity". Measured on the wasm visor at
		// theskywirenetwork.net. Same reason stcpr and sudph stay off here.
		log.Debug("quic transport is not available in a browser; not started")
		return nil
	}
	// QUIC is on by default, like stcpr/sudph — a visor accepts every transport
	// type it can. quic_port (if set) PINS the UDP port for a stable firewall
	// rule / AR registration; left 0 it binds an ephemeral port, exactly as
	// sudph_port does. The QUIC client registers whatever port it actually bound
	// with the address resolver (BindQUIC), so a random port works and survives
	// restarts via re-registration. QUIC doesn't hole-punch (it dials AR-resolved
	// addresses), so unlike sudph it needs no STUN gate and starts immediately.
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

	// The on-disk CSV log store has been retired — historical
	// bandwidth/latency now lives in the bbolt-backed stats store
	// (pkg/visor/stats), reachable via /stats/transports/history and
	// the GetTransportLogs RPC. This in-memory store only exists so
	// a transport that closes and re-opens within the same visor
	// session preserves its cumulative byte counters across the gap.
	// LogStore.Type / LogStore.Location in config are no-ops; warn
	// if a config still requests file-mode so operators notice.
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
		// Wrap the HTTP-backed discovery client so GetAllTransports
		// reads the CXO tpd-all-transports snapshot first, falling
		// back to HTTP on miss. The bulk-fetch path is what
		// calculateLocalRoutes / autoconnect / hvui burn round-trips
		// on; per-edge lookups keep going to HTTP.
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
	// Static WS peers (transport.ws_table): pin PK → wss:// URL so a WS transport
	// can be dialed with no address-resolver lookup, the WS analog of skywire-tcp.
	// nil when unconfigured (runtime/autoconnect entries still work — the WS
	// client tolerates a nil table).
	var wsTable stcp.PKTable
	if v.conf.Transport != nil && len(v.conf.Transport.WSTable) > 0 {
		wsTable = stcp.NewTable(v.conf.Transport.WSTable)
	}
	// Static WT peers (transport.wt_table): pin PK → {url, cert_hash} so a WT
	// transport dials with no AR lookup. nil when unconfigured (the WT client
	// tolerates it; runtime/autoconnect entries still work).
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
	// WebRTC ICE servers: the configured STUN servers, prefixed with the stun:
	// scheme the WebRTC stack wants. Set on the factory now; the WEBRTC client is
	// started after dmsg comes up (init_dmsg → InitClient), since its signaling
	// rides the dmsg client. WebRTC is on by default, like stcpr/sudph — a visor
	// accepts every transport type it can, so browser visors (which can't do
	// stcpr/sudph/quic) can always reach it.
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
	// Transport-port wiring (see docs/design/transport-port-unification.md +
	// wasm-public-autoconnect.md):
	//   - transport_port SET   → QUIC+sudph share one master UDP socket AND
	//     stcpr+WS share that same TCP port (full unification, opt-in).
	//   - transport_port UNSET → phase 2 default: stcpr+WS still share a TCP cmux,
	//     bound on the stcpr port (random if unset), so EVERY visor accepts
	//     WebSocket on its stcpr socket with NO config and NO port change (the
	//     cmux peeks: WS-upgrade → WS, else raw handshake → stcpr; existing stcpr
	//     peers unaffected). This is what lets a browser visor reach any visor
	//     over WS. UDP-side unification stays opt-in (it would shift sudph's port).
	// A visor running the in-process dmsg server on its own key shares this
	// TCP port with it by default: the server binds nothing of its own unless
	// dmsg.server.local_address says otherwise. Decided before the bind — the
	// cmux branch cannot be added afterwards.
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
	// Shared construction (pkg/visor/visorcore) — the same seam the wasm edge
	// uses. Serve stays in this visor's own WaitGroup-wrapped goroutine below
	// (the close-stack needs the wg handle for graceful shutdown); dmsg-client
	// init is deferred to the init_dmsg stage; and the gated stcp*/sudph/ws/wt/
	// quic clients register from their own init modules — so no DmsgC, Serve, or
	// DialOnlyClients are passed here.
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

	// Create a separate dmsg client with the TPS identity.
	// Reuses the visor's dmsg discovery URL but with TPS keys.
	//
	// MinSessions defaults to the VISOR's own sessions_count, not 0. Zero means
	// "connect to every server in the deployment" AND disables the idle-session
	// reaper (reapIdleSessionsLoop returns immediately at <=0), so the setup
	// node's sessions only ever grow. Measured on a visor with
	// sessions_count: 2 — the main client held 6 sessions while this one held 9,
	// one per server in the deployment, permanently.
	//
	// Connect-to-all was never needed for reachability: a dmsg client is dialed
	// via the delegated servers published in its own discovery entry, so peers
	// find it through those regardless of how many it holds. What connect-to-all
	// buys is a rendezvous shortcut; what it costs is N_visors x N_servers
	// connections across the fleet, which is the shape that does not scale.
	// transport.tps_dmsg.min_sessions still overrides for a deployment that
	// wants the old behavior (0 = all).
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
	// Seed the deployment service PKs into tpsDmsgC's entry cache
	// BEFORE swapping in dmsgfirst — same reason as the main dmsgC
	// path in initDmsg. Without the seed, dmsgfirst's primary
	// DialStream(dmsgdiscPK) cache-misses, recurses through the
	// disc client, and overflows the goroutine stack.
	v.seedDmsgServiceEntries(tpsDmsgC, log)
	// Same dmsgfirst upgrade as the main dmsgC: avoids pinning the
	// embedded TPS's discovery refresh to plain HTTP for the process
	// lifetime when initDmsgHTTP's dmsgDC isn't ready at construction.
	// Primary path uses v.dmsgDC (direct-client-backed) — see initDmsg.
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

	// Prefer the dmsg SD URL. The autoconnect's discovery client is the
	// dmsg-HTTP transport (v.serviceDisc.Client, built from the dmsg URL in
	// initDiscovery), so a clearnet HTTP SD URL can't work here anyway — pairing
	// e.g. sd.skycoin.com with the dmsg-http client makes the connector dial it
	// over dmsg → "invalid host address: Invalid public key". The default config
	// is dmsg-only (the dmsg URL lives in ServiceDisc); legacy dual configs put
	// it in ServiceDiscDmsg. Take whichever holds the dmsg URL, never a clearnet
	// one — no plain-HTTP service-discovery fallback.
	serviceDisc := v.conf.Launcher.ServiceDiscDmsg
	if serviceDisc == "" {
		serviceDisc = v.conf.Launcher.ServiceDisc
	}
	if serviceDisc == "" {
		log.Debug("service discovery not configured (no dmsg URL); skipping public autoconnect")
		return nil
	}

	// todo: refactor updatedisc: split connecting to services in updatedisc and
	// advertising oneself as a service. Currently, config is tailored to
	// advertising oneself and requires things like port that are not used
	// in connecting to services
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
	// 0 = every public visor. The quantity only reaches the HTTP service-
	// discovery fallback, which a visor uses when its CXO snapshot has no public
	// visors — a browser visor, typically. Asking for 3 there left a tab three
	// candidates (and so at most three relays, often on one machine) where a
	// native visor reads every public visor from the snapshot.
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
	if v.tpM != nil {
		v.tpM.ClientStartDeferred(types.SUDPH)
	}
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
	// Always attempt to deregister stale entries on startup.
	// This handles the case where visor crashed while public and restarts,
	// ensuring old service discovery entries are cleaned up before re-registering.
	v.serviceDisc.VisorUpdater(0).Stop()

	if !v.conf.Public {
		return nil
	}
	logger := v.MasterLogger().PackageLogger("public_visor")

	stcpr, ok := v.tpM.Stcpr()
	if !ok {
		logger.Warn("No stcpr client found, stopping")
		return nil
	}
	addr, err := stcpr.LocalAddr()
	if err != nil {
		logger.Warn("Failed to get STCPR local addr")
		return nil
	}
	port, err := netutil.ExtractPort(addr)
	if err != nil {
		logger.Warn("Failed to get STCPR port")
		return nil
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
			// Count DISTINCT remote visors, not raw transports. The drain cap is
			// meant to describe how many peers this visor serves — its real load —
			// so holding several transport TYPES to the same peer (stcpr + sudph +
			// squicr, for route/path diversity) must count as one, not inflate the
			// cap. Otherwise adding transport types would re-trigger the drain even
			// though the peer set is unchanged.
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
		return nil
	}

	// Store the updater so the OnExternalSTCPR callback can access it
	v.publicVisor.mu.Lock()
	v.publicVisor.updater = publicUpdater
	v.publicVisor.mu.Unlock()

	publicUpdater.Start()

	v.log.Debugf("Sent request to register visor as public")
	v.pushCloseStack("public visor updater", func() error {
		publicUpdater.Stop()
		return nil
	})
	return nil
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
			// Reset counter and keep trying. The visor should not shut down
			// because of transient DMSG issues — many have been fixed and the
			// self-transport test is not a reliable indicator of visor health.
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
	// CXO mirroring installed means CXO owns registration. This visor publishes
	// its full transport list as one snapshot leaf and TPD's aggregator
	// reconciles against it: entries absent from the snapshot are deregistered,
	// and a dropped registration is re-asserted by the next publish. Nothing
	// here has anything to repair.
	//
	// Deliberately no HTTP backstop for a stalled feed. It would not be one: a
	// stalled feed's real failure is that new registrations never land, and
	// this function cannot register anything — it only deletes TPD entries the
	// visor no longer holds. Running it anyway would clear the visible symptom
	// (stale entries) while the actual outage continued unnoticed, which is
	// worse than not running it. A stalled publisher is meant to be found by
	// looking at publisher health (`visor state --jq '.cxo'`) and fixed, not
	// papered over from a second code path.
	//
	// The 5-minute HTTP pass below is for visors that are not on CXO at all —
	// Stats.Disabled, or buildStatsPublisher having failed (non-fatal by
	// design, see init_stats.go). That is a different deployment mode, not a
	// fallback.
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

	// Diff both directions from the two sets we already hold.
	//
	// Was a nested loop over tpdIDs x localIDs — a million comparisons per pass
	// on a visor carrying ~1000 transports, every 5 minutes, to find a handful
	// of stale IDs.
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

	// Missing: local but not reflected in TPD — our published set did not take.
	// This is the signal pkg/transport's discovery-conformance loop used to
	// produce on its own 5-minute timer with its own GetTransportsByEdge call.
	// Nothing ever read the DiscoveryConformance value it stored, so the only
	// outcome was this warning; we already have both sets here, so it costs
	// nothing and the fleet stops issuing a second identical TPD query.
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
		// tpdDmsgReadyWait bounds how long boot waits for dmsg to be ready
		// before the transport-discovery attempt. The select on dmsgC.Ready()
		// returns early once ready; this cap just prevents a never-ready dmsg
		// from blocking boot here indefinitely.
		tpdDmsgReadyWait = 60 * time.Second
		// tpdBootWait bounds how long boot tries to reach the transport
		// discovery before proceeding without it. Long enough to cover a
		// deployment that is merely slow to answer, short enough that an
		// unreachable one costs a visor half a minute rather than its whole
		// control plane.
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

	// Resolve the transport-discovery URL. Prefer the dmsg address; use the
	// plain-HTTP URL only when no dmsg address is configured. There is no
	// fallback between the two transports: a dmsg-only deployment that cannot
	// yet reach the TPD over dmsg retries the dmsg path rather than silently
	// degrading to the (empty) HTTP URL — which previously resolved to
	// http://localhost and wedged boot forever (tries=0).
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

	// One bounded attempt on the boot path, so the common case (TPD reachable)
	// is connected by the time the transport manager starts and nothing below
	// changes.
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

	// Boot must NOT wait on the transport discovery. Constructing the client
	// does network I/O (an httpauth nonce fetch), and this used to retry it
	// unbounded on context.Background() — so a visor that could not reach the
	// TPD never finished starting. The transport module gates the RPC server,
	// the launcher (dmsgpty, the hypervisor RPC, every app listener) and the
	// router, so such a visor holds dmsg sessions, answers nothing and cannot
	// be managed remotely for as long as the TPD is away.
	//
	// That cascades. The deployment services are reached over dmsg, so when a
	// visor co-located with the TPD wedges this way it takes the TPD with it,
	// and every visor that restarts afterwards wedges on the missing TPD —
	// observed in production spreading host by host with a rollout.
	//
	// Transports work before they are registered and registration is already
	// retried on a timer, so carry on with a deferred client that connects in
	// the background.
	log.WithField("tpd", tpdURL).
		Warn("Transport discovery unreachable at boot; continuing without it and connecting in the background")
	return transport.NewDeferredDiscoveryClient(v.ctx, log, tpdDeferredRetry, connect), nil
}

// newV6ForcedHTTPClient returns an *http.Client whose underlying
// Transport.DialContext forces "tcp6" for every dial. Used by
// initTransport when the operator's AR URL is plain HTTP, to bind
// the AR over a v6 socket so the AR server captures RemoteAddrV6
// per #1525 Phase 2b. The 10s dial timeout matches the visor's
// general AR-reach budget; the 30s overall timeout is conservative
// for a small POST (bind payload). When the AR has no AAAA record
// or the host has no v6 connectivity, dials fail quickly and the
// AR client falls through to v4-only behavior — see
// addrresolver.httpClient.initHTTPClient's best-effort v6 init.
func newV6ForcedHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _ string, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp6", addr)
		},
	}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

// dmsgServerSharesTransportPort reports whether the in-process dmsg server
// should serve on the visor's shared transport TCP port rather than bind its
// own. It does when it is enabled, runs on the visor's key (a standalone
// config_path server has its own key and its own addresses), and the operator
// has not pinned it to an address with dmsg.server.local_address.
func dmsgServerSharesTransportPort(conf *visorconfig.V1) bool {
	if conf == nil || conf.Dmsg == nil || conf.Dmsg.Server == nil {
		return false
	}
	s := conf.Dmsg.Server
	return s.Enabled && s.ConfigPath == "" && s.LocalAddress == ""
}
