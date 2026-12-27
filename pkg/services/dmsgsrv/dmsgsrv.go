// Package dmsgsrv pkg/services/dmsgsrv/dmsgsrv.go c3-vis-appsvc
//
// dmsg-server as a pkg/services.Service, a run-loop wrapper over pkg/dmsg/dmsgserver used by
// `skywire svc run` and `skywire dmsg server start`.
package dmsgsrv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/serverfeed"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgserver"
	"github.com/skycoin/skywire/pkg/geoip"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/services"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skyquic"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// Type is the registry key used in services.json blocks.
const Type = "dmsg-server"

func init() {
	services.Register(Type, factory)
}

// Config is dmsgserver.Config plus the auth, pprof and metrics knobs. A services.json block
// parses all of them from one flat object.
type Config struct {
	dmsgserver.Config

	// ConfigPath, if set, is a dmsg-server JSON file read at Run. Its values overwrite the inline
	// dmsgserver.Config.
	ConfigPath string `json:"config_path,omitempty"`

	// AuthPassphrase is the shared secret presented to the discovery for "official" server
	// registration.
	AuthPassphrase string `json:"auth_passphrase,omitempty"`
	// PProfMode / PProfAddr — pass-through to dmsgcmdutil.InitPProf.
	PProfMode string `json:"pprof_mode,omitempty"`
	PProfAddr string `json:"pprof_addr,omitempty"`
	// MetricsAddr is the address to expose Prometheus metrics on
	// (empty disables metrics).
	MetricsAddr string `json:"metrics_addr,omitempty"`
}

// EntryVersion is the discovery entry version for a visor's folded-in server, including the
// commit. It is "" for dev builds, which keeps the "0.0.1" default.
func EntryVersion() string { return dmsgEntryVersion() }

func dmsgEntryVersion() string {
	if v := buildinfo.Get().Version; v != "" && v != "unknown" {
		return v
	}
	return ""
}

// LoadFile reads a standalone dmsg-server JSON config, for callers that merge it with inline
// block fields.
func LoadFile(path string) (*dmsgserver.Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("dmsg-server: read config %q: %w", path, err)
	}
	var c dmsgserver.Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("dmsg-server: parse config %q: %w", path, err)
	}
	return &c, nil
}

// factory parses a services.json block into a Config and returns a
// Service.
func factory(raw json.RawMessage, log *logging.Logger) (services.Service, error) {
	cfg, err := ParseBlock(raw)
	if err != nil {
		return nil, err
	}
	return New(cfg, log), nil
}

// ParseBlock decodes a services.json block into a Config, ignoring unknown fields such as
// "type" and "name".
func ParseBlock(raw []byte) (*Config, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("dmsg-server: parse block: %w", err)
	}
	return &c, nil
}

// New builds a Service from a parsed Config, as the dmsg-server start command does.
func New(cfg *Config, log *logging.Logger) services.Service {
	return &service{cfg: cfg, log: log}
}

type service struct {
	cfg *Config
	log *logging.Logger
}

// Run is the long-lived loop with the HTTP API, dmsg client, dmsghttp, pprof and optional
// route setup-node.
func (s *service) Run(ctx context.Context) error {
	// The file at ConfigPath wins over the inline config, so a block can embed it or point to an
	// existing file.
	if s.cfg.ConfigPath != "" {
		fileConf, err := LoadFile(s.cfg.ConfigPath)
		if err != nil {
			return err
		}
		s.cfg.Config = *fileConf
	}
	cfg := &s.cfg.Config // alias for the resolved dmsgserver.Config
	log := s.log

	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = dmsg.DefaultMaxSessions
	}
	if cfg.HTTPAddress == "" {
		addr, err := healthAddr(cfg.LocalAddress)
		if err != nil {
			return err
		}
		cfg.HTTPAddress = addr
	}

	var m metrics.Metrics
	if s.cfg.MetricsAddr == "" {
		m = metrics.NewEmpty()
	} else {
		m = metrics.NewVictoriaMetrics()
	}
	metricsutil.ServeHTTPMetrics(ctx, log, s.cfg.MetricsAddr)

	r := httputil.NewRouter()
	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)

	srvAPI := dmsgserver.NewServerAPI(r, log, m)

	// Convert peer config to dmsg.PeerEntry.
	var peers []dmsg.PeerEntry
	for _, p := range cfg.Peers {
		peers = append(peers, dmsg.PeerEntry{PK: p.PubKey, Addr: p.Address})
	}

	srvConf := dmsg.ServerConfig{
		MaxSessions:    cfg.MaxSessions,
		UpdateInterval: cfg.UpdateInterval,
		// Advertise the real build version in the discovery entry. An unknown build keeps "0.0.1".
		Version:               dmsgEntryVersion(),
		AuthPassphrase:        s.cfg.AuthPassphrase,
		Peers:                 peers,
		AcceptedPeerPKs:       cfg.AcceptedPeerPKs,
		MaxPeerLinks:          cfg.MaxPeerLinks,
		MaxRelayedStreams:     cfg.MaxRelayedStreams,
		AcceptRelayedRequests: !cfg.RejectRelayedRequests,
	}

	deployments := cfg.NormalizedDeployments()
	if len(deployments) == 0 {
		return errors.New("dmsg-server: no dmsg-discoveries configured; set 'discovery' or 'dmsg' in config")
	}

	// Strict dmsg-only: every deployment must carry a discovery_dmsg PK so the
	// server registers + resolves over dmsg with no plain-HTTP egress.
	discPKs := make([]cipher.PubKey, len(deployments))
	for i, d := range deployments {
		pk := dmsgserver.PKFromDmsgURL(d.DiscoveryDmsg)
		if pk == (cipher.PubKey{}) {
			return fmt.Errorf("dmsg-server: deployment %q has no discovery_dmsg; "+
				"strict dmsg-only registration requires it", d.Discovery)
		}
		discPKs[i] = pk
	}

	// Build the transit dmsg client BEFORE the server so even the first
	// (seq-0) registration goes over dmsg, never plain HTTP.
	dmsgC, dClient, closeDmsg := s.buildTransitDmsg(ctx, deployments, discPKs)
	defer closeDmsg()

	// Peer discovery reads the servers from dmsg discovery's feed, held on the
	// transit client, and asks over dmsg HTTP only while the feed has none.
	serversFeed := dmsgdServersFeed(dmsgC, discPKs[0], log)
	defer serversFeed.Close()
	discClient := disc.NewCXOServersClient(newDmsgOnly(dmsgC, discPKs[0], log),
		func(context.Context) ([]*disc.Entry, bool) { return serverfeed.Servers(serversFeed) })
	srv := dmsg.NewServer(cfg.PubKey, cfg.SecKey, discClient, &srvConf, m)
	srv.SetLogger(log)

	// The embedded geoip DB opens on the first lookup (geoip.Shared): ~60 MB of
	// heap, paid only if a geo field is ever asked for.
	if !geoip.Embedded() {
		log.Warn("no embedded geoip DB in this build; LookupIPGeo will return empty geo fields")
	} else {
		srv.SetGeoLookup(func(ip net.IP) (country, region string, lat, lon float64) {
			geoDB, err := geoip.Shared()
			if err != nil {
				return "", "", 0, 0
			}
			res, err := geoip.Lookup(geoDB, ip.String())
			if err != nil || res == nil {
				return "", "", 0, 0
			}
			if res.Latitude != nil {
				lat = *res.Latitude
			}
			if res.Longitude != nil {
				lon = *res.Longitude
			}
			return res.CountryCode, res.RegionCode, lat, lon
		})
	}

	for i := 1; i < len(deployments); i++ {
		extra := deployments[i]
		srv.AddDiscoveryDualStack(
			newDmsgOnly(dmsgC, discPKs[i], log),
			extra.AdvertisedAddress,
			extra.AdvertisedAddressV6,
			discPKs[i],
		)
	}

	// ListenAndServe carries only the v4 address, so set v6 here. Empty leaves AddressV6 out of
	// discovery.
	primaryAdvertisedV6 := deployments[0].AdvertisedAddressV6
	if primaryAdvertisedV6 == "" {
		primaryAdvertisedV6 = cfg.PublicAddressV6
	}
	srv.SetAdvertisedAddrV6(primaryAdvertisedV6)

	srvAPI.SetDmsgServer(srv)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() {
		if err := srvAPI.Close(); err != nil {
			log.WithError(err).Info("Closed server.")
		} else {
			log.Info("Closed server.")
		}
	}()

	primaryAdvertised := deployments[0].AdvertisedAddress
	if primaryAdvertised == "" {
		primaryAdvertised = cfg.PublicAddress
	}

	// Unless ws_address is set, serve WebSocket on the main TCP port so browsers need no extra
	// port. See docs/design/dmsg-server-protocol-unification.md.
	mainWSURL := ""
	var wssHost string      // <DNSLabel>.<suffix> this server's wss advert + built-in TLS use
	var wssAliases []string // the deployment's earlier names for this server, still answered
	if cfg.WSAddress == "" && primaryAdvertised != "" && !strings.HasPrefix(primaryAdvertised, ":") {
		mainWSURL = "ws://" + primaryAdvertised + "/dmsg"
		// Advertise wss:// from this PK so HTTPS browsers can connect through a TLS front (Caddy).
		// The deployment-wide suffix applies only to fleet servers, which have DNS records.
		suffix := strings.TrimPrefix(cfg.WSSDomainSuffix, ".")
		if suffix == "" && deployment.Prod.KnownDmsgServer(cfg.PubKey) {
			suffix = strings.TrimPrefix(deployment.Prod.WSSDomainSuffix, ".")
			wssAliases = deployment.Prod.WSSAliasHosts(cfg.PubKey.DNSLabel())
		}
		if suffix != "" {
			wssHost = cfg.PubKey.DNSLabel() + "." + suffix
			mainWSURL = "wss://" + wssHost + "/dmsg"
			proxyTarget := primaryAdvertised
			if _, port, perr := net.SplitHostPort(primaryAdvertised); perr == nil {
				proxyTarget = "127.0.0.1:" + port
			}
			log.WithField("ws_url", mainWSURL).Infof("dmsg-ws: advertising wss — front with TLS (Caddy: %s { reverse_proxy %s }) or set ws_tls_address to self-terminate", wssHost, proxyTarget)
		} else {
			log.WithField("ws_url", mainWSURL).Info("Serving dmsg over WebSocket on the main port (unified).")
		}
	}

	// WebTransport is on by default on the QUIC UDP socket. public_address_wt overrides,
	// disable_wt opts out, and an explicit WTAddress uses its own socket below.
	mainWTURL := ""
	if !cfg.DisableWT && cfg.WTAddress == "" && primaryAdvertised != "" && !strings.HasPrefix(primaryAdvertised, ":") {
		mainWTURL = "https://" + primaryAdvertised + "/dmsg"
		if cfg.PublicAddressWT != "" {
			mainWTURL = cfg.PublicAddressWT
		}
		log.WithField("wt_url", mainWTURL).Info("dmsg-wt: advertising WebTransport on the main UDP port (shared with QUIC).")
	}

	go srvAPI.RunBackgroundTasks(runCtx)
	log.WithField("addr", cfg.HTTPAddress).Info("Serving server API...")
	go func() {
		if err := srvAPI.ListenAndServe(cfg.LocalAddress, primaryAdvertised, cfg.HTTPAddress, mainWSURL, mainWTURL); err != nil {
			log.Errorf("Serve: %v", err)
			cancel()
		}
	}()

	// Opt-in built-in wss with Let's Encrypt, so no proxy is needed. It requires :443 and is best
	// effort, so hosts with several servers or a busy :443 use Caddy.
	if cfg.WSTLSAddress != "" {
		if wssHost == "" {
			log.Warn("dmsg-ws-tls: ws_tls_address set but no wss host derivable (need wss_domain_suffix or a known fleet PK) — skipping built-in TLS")
		} else {
			cacheDir := cfg.WSTLSCacheDir
			if cacheDir == "" {
				cacheDir = "dmsg-autocert"
				if cfg.Path != "" {
					cacheDir = filepath.Join(filepath.Dir(cfg.Path), "dmsg-autocert")
				}
			}
			ServeWSTLS(log, srv, cfg.WSTLSAddress, cacheDir, wssHost, mainWSURL, wssAliases...)
		}
	}

	// Opt-in WebSocket on a separate port, replacing the main-port one. It needs both ws_address
	// and public_address_ws.
	if cfg.WSAddress != "" && cfg.PublicAddressWS != "" {
		wsLis, werr := net.Listen("tcp", cfg.WSAddress)
		if werr != nil {
			log.WithError(werr).Warnf("dmsg-ws: failed to bind WS listener on %s; serving without WebSocket", cfg.WSAddress)
		} else {
			log.WithField("ws_addr", cfg.WSAddress).WithField("ws_url", cfg.PublicAddressWS).Info("Serving dmsg over WebSocket...")
			go func() {
				// Only log a WS serve failure. cancel() here would stop the whole server and drop every
				// client session.
				if err := srv.ServeWS(wsLis, cfg.PublicAddressWS); err != nil {
					log.WithError(err).Warn("dmsg-ws: WebSocket serving stopped; continuing without it (TCP/QUIC unaffected)")
				}
				wsLis.Close() //nolint:errcheck,gosec
			}()
		}
	} else if cfg.WSAddress != "" {
		log.Warn("dmsg-ws: ws_address set without public_address_ws; WebSocket disabled (no URL to advertise)")
	}

	// Optional WebTransport on its own UDP socket, where browsers pin the cert hash and need no
	// CA. It is best effort and needs wt_address and public_address_wt.
	if cfg.WTAddress != "" && cfg.PublicAddressWT != "" {
		wtConn, werr := net.ListenPacket("udp", cfg.WTAddress)
		if werr != nil {
			log.WithError(werr).Warnf("dmsg-wt: failed to bind UDP listener on %s; serving without WebTransport", cfg.WTAddress)
		} else if cert, cerr := skyquic.NewRotatingWebTransportCert(); cerr != nil {
			wtConn.Close() //nolint:errcheck,gosec
			log.WithError(cerr).Warn("dmsg-wt: failed to generate WebTransport certificate; serving without WebTransport")
		} else {
			log.WithField("wt_addr", cfg.WTAddress).WithField("wt_url", cfg.PublicAddressWT).Info("Serving dmsg over WebTransport...")
			go func() {
				// Only log a WebTransport serve failure. cancel() here would stop the whole server and drop
				// every visor's session.
				if err := srv.ServeWebTransport(wtConn, cfg.PublicAddressWT, cert); err != nil {
					log.WithError(err).Warn("dmsg-wt: WebTransport serving stopped; continuing without it (TCP/QUIC/WS unaffected)")
				}
				wtConn.Close() //nolint:errcheck,gosec
				cert.Close()
			}()
		}
	} else if cfg.WTAddress != "" {
		log.Warn("dmsg-wt: wt_address set without public_address_wt; WebTransport disabled (no URL to advertise)")
	}

	go s.serveDmsgSurfaces(runCtx, cancel, dmsgC, dClient, srv)

	<-runCtx.Done()
	return nil
}

// serveDmsgSurfaces serves health and pprof over the transit dmsg client, and the route
// setup-node if configured.
func (s *service) serveDmsgSurfaces(
	ctx context.Context,
	cancel context.CancelFunc,
	dmsgC *dmsg.Client,
	dClient disc.APIClient,
	srv *dmsg.Server,
) {
	cfg := &s.cfg.Config
	log := s.log

	startedAt := time.Now()
	var healthDiscovery string
	if deps := cfg.NormalizedDeployments(); len(deps) > 0 {
		healthDiscovery = deps[0].DiscoveryDmsg
		if healthDiscovery == "" {
			healthDiscovery = deps[0].Discovery
		}
	}
	dmsgAddr := fmt.Sprintf("%s:%d", cfg.PubKey.Hex(), dmsg.DefaultDmsgHTTPPort)
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var peerPKs []string
		for _, p := range cfg.Peers {
			peerPKs = append(peerPKs, p.PubKey.Hex())
		}
		resp := httputil.HealthCheckResponse{
			ServiceName:   "dmsg-server",
			BuildInfo:     buildinfo.Get(),
			StartedAt:     startedAt,
			DmsgAddr:      dmsgAddr,
			DmsgDiscovery: healthDiscovery,
			PeerServers:   peerPKs,
		}
		if srv != nil {
			st := srv.Stats()
			resp.DmsgServer = httputil.DmsgServerHealthOf(st.ClientSessions, st.PeerSessions, st.ActiveStreams, st.StreamsRelayed, st.BytesUp, st.BytesDown)
		}
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})

	// Fold pprof + /debug/log onto the main dmsg :80 (survey-gated) instead of a
	// separate :81 listener. The ring buffer captures recent global-logger output.
	rb := logging.RingBufferHooked(ctx, cfg.LogHookLevel)
	handler := dmsghttp.WithDebug(healthMux, deployment.Prod.SurveyWhitelist, rb.Bytes)
	go func() {
		if err := dmsghttp.ListenAndServe(ctx, cfg.SecKey, handler, dClient,
			dmsg.DefaultDmsgHTTPPort, dmsgC, log); err != nil {
			log.WithError(err).Error("DMSG HTTP server stopped")
		}
	}()
	log.Infof("DMSG HTTP (health/debug) available at %s", dmsgAddr)

	if cfg.EnableRouteSetup {
		go s.serveRouteSetup(ctx, dmsgC)
	} else {
		log.Info("Route setup-node disabled (enable with enable_route_setup in config)")
	}

	<-ctx.Done()
	_ = cancel
}

// serveRouteSetup hosts the route setup-node on the dmsg setup port, one RPC server per
// stream.
func (s *service) serveRouteSetup(ctx context.Context, dmsgC *dmsg.Client) {
	snLog := logging.MustGetLogger("dmsg-server:setup-node")
	snLog.Info("Starting integrated route setup-node")

	lis, lisErr := dmsgC.Listen(skyenv.DmsgSetupPort)
	if lisErr != nil {
		snLog.WithError(lisErr).Error("Failed to listen on setup port")
		return
	}
	defer lis.Close() //nolint:errcheck

	snLog.WithField("dmsg_port", skyenv.DmsgSetupPort).Info("Route setup-node listening")
	serveSetupConns(ctx, lis, router.WrapDmsgClient(dmsgC), setupFirstRequestWithin, snLog)
}

// maxConcurrentSetups bounds the setup requests served at once.
const maxConcurrentSetups = 20

// setupConnTimeout is the gateway timeout. The conn deadline adds a margin
// so a peer that sends nothing cannot hold a slot past it.
const setupConnTimeout = 2 * time.Minute

// setupFirstRequestWithin is how long a peer may hold a slot before it asks for anything.
const setupFirstRequestWithin = 10 * time.Second

// setupConn gives a conn its full time once the first request arrives.
type setupConn struct {
	net.Conn
	asked bool
}

func (c *setupConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && !c.asked {
		c.asked = true
		c.SetDeadline(time.Now().Add(setupConnTimeout + 10*time.Second)) //nolint:errcheck,gosec
	}
	return n, err
}

// serveSetupConns serves at most maxConcurrentSetups conns at once. When full it stops
// accepting, so the backlog absorbs bursts.
func serveSetupConns(ctx context.Context, lis net.Listener, dialer network.Dialer, firstRequestWithin time.Duration, snLog *logging.Logger) {
	sem := make(chan struct{}, maxConcurrentSetups)
	setupMetrics := setupmetrics.NewEmpty()

	for {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		conn, accErr := lis.Accept()
		if accErr != nil {
			<-sem
			if ctx.Err() != nil || errors.Is(accErr, dmsg.ErrEntityClosed) || errors.Is(accErr, net.ErrClosed) {
				snLog.Debug("Route setup-node listener stopped")
				return
			}
			snLog.WithError(accErr).Warn("Failed to accept setup stream")
			continue
		}

		addr, ok := conn.RemoteAddr().(dmsg.Addr)
		if !ok {
			conn.Close() //nolint:errcheck,gosec
			<-sem
			continue
		}
		snLog.WithField("remote_pk", addr.PK).Debug("Accepted route setup request")

		gw := &router.SetupRPCGateway{
			Metrics: setupMetrics,
			Ctx:     ctx,
			Conn:    conn,
			ReqPK:   addr.PK,
			Dialer:  dialer,
			Timeout: setupConnTimeout,
		}

		rpcS := rpc.NewServer()
		if regErr := router.RegisterSetupRPCGateway(rpcS, "SetupRPCGateway", gw); regErr != nil {
			snLog.WithError(regErr).Error("Failed to register setup RPC")
			conn.Close() //nolint:errcheck,gosec
			<-sem
			continue
		}

		go func() {
			defer func() { <-sem }()
			defer conn.Close()                                   //nolint:errcheck
			conn.SetDeadline(time.Now().Add(firstRequestWithin)) //nolint:errcheck,gosec
			rpcS.ServeConn(&setupConn{Conn: conn})
		}()
	}
}

// newDmsgOnly returns a discovery client that uses only dmsg, with no plain-HTTP fallback.
// dmsgC must be able to resolve discPK.
func newDmsgOnly(dmsgC *dmsg.Client, discPK cipher.PubKey, log *logging.Logger) disc.APIClient {
	dmsgURL := fmt.Sprintf("http://%s:%d", discPK.Hex(), dmsg.DefaultDmsgHTTPPort)
	tr := dmsghttp.MakeHTTPTransport(context.Background(), dmsgC)
	return disc.NewHTTP(dmsgURL, &http.Client{Transport: tr}, log)
}

// buildTransitDmsg builds the transit client before the server so the first registration goes
// over dmsg. Servers and discovery PKs resolve locally. It also returns a close func.
func (s *service) buildTransitDmsg(ctx context.Context, deployments []dmsgserver.Deployment, discPKs []cipher.PubKey) (*dmsg.Client, disc.APIClient, func()) {
	cfg := &s.cfg.Config
	log := s.log

	// Point the server's own entry at loopback, as dialing its public address hairpins and fails
	// behind Docker or NAT. Fall back to it if LocalAddress has no port.
	selfAddr := cfg.PublicAddress
	if _, port, perr := net.SplitHostPort(cfg.LocalAddress); perr == nil && port != "" {
		selfAddr = net.JoinHostPort("127.0.0.1", port)
	}
	serverEntry := &disc.Entry{
		Version: "0.0.1",
		Static:  cfg.PubKey,
		Server: &disc.Server{
			Address:           selfAddr,
			AvailableSessions: cfg.MaxSessions,
		},
	}
	servers := []*disc.Entry{serverEntry}
	seenPK := map[cipher.PubKey]struct{}{cfg.PubKey: {}}
	addServer := func(e *disc.Entry) {
		if e == nil {
			return
		}
		if _, ok := seenPK[e.Static]; ok {
			return
		}
		seenPK[e.Static] = struct{}{}
		servers = append(servers, e)
	}
	for _, d := range deployments {
		for _, e := range d.Servers {
			addServer(e)
		}
	}
	// Seed the embedded servers only for a discovery this server serves, or private and e2e
	// deployments dial public production servers.
	for _, pk := range discPKs {
		for _, e := range deployment.EmbeddedServersForDiscoveryPK(pk) {
			addServer(e)
		}
	}

	// Give self and each discovery PK a synthetic entry, so DialStream(discPK) goes by peer relay
	// without a discovery lookup.
	keys := append(cipher.PubKeys{cfg.PubKey}, discPKs...)
	dClient := direct.NewClient(direct.GetAllEntries(keys, servers), log)

	conf := &dmsg.Config{MinSessions: 0}
	// Do not wait for Ready(). On a fleet-wide cold start every server would block before
	// listening, and none could come up.
	dmsgC := dmsg.NewClient(cfg.PubKey, cfg.SecKey, dClient, conf)
	dmsgC.SetLogger(log)
	go dmsgC.Serve(ctx)
	closeFn := func() {
		if cerr := dmsgC.Close(); cerr != nil {
			log.WithError(cerr).Debug("transit dmsg client close")
		}
	}
	return dmsgC, dClient, closeFn
}

// dmsgdServersFeed holds dmsg discovery's clients-by-server feed, whose
// server leaves are the registered servers, over the transit client.
func dmsgdServersFeed(dmsgC *dmsg.Client, discPK cipher.PubKey, log *logging.Logger) *cxosub.Manager {
	mgr := cxosub.NewManager(cxosub.Deps{
		Dmsg: func() *dmsg.Client { return dmsgC },
		FeedSpec: func(f cxosub.Feed) (cipher.PubKey, uint16, string, error) {
			if f != cxosub.FeedDMSGDClientsByServer {
				return cipher.PubKey{}, 0, "", fmt.Errorf("feed %s is not held here", cxosub.FeedString(f))
			}
			return discPK, skyenv.DmsgDMSGDClientsByServerCXOPort, serverfeed.Prefix, nil
		},
		Log: log,
	}, 0)
	mgr.Pin(cxosub.FeedDMSGDClientsByServer)
	return mgr
}

// healthAddr is the health address for a server listening on local: the
// port after its own, on every interface.
func healthAddr(local string) (string, error) {
	_, p, err := net.SplitHostPort(local)
	if err != nil {
		return "", fmt.Errorf("dmsg-server: parse local_address %q: %w", local, err)
	}
	hp, err := strconv.Atoi(p)
	if err != nil {
		return "", fmt.Errorf("dmsg-server: parse local_address port %q: %w", local, err)
	}
	return ":" + strconv.Itoa(hp+1), nil
}
