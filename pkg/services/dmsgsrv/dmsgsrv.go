// Package dmsgsrv pkg/services/dmsgsrv/dmsgsrv.go c3-vis-appsvc
//
// dmsg-server as a pkg/services.Service. Wraps the existing
// pkg/dmsg/dmsgserver primitives (Config, ServerAPI) so the
// multi-service supervisor (`skywire svc run`) can host a dmsg-server
// alongside dmsg-discovery and the rest of the deployment services
// in one process.
//
// The standalone `skywire dmsg server start` cobra command keeps
// working — it parses flags + JSON config into a dmsgsrv.Config and
// hands off to Run. The low-level dmsg-server primitives stay in
// pkg/dmsg/dmsgserver; this package is purely the run-loop wrapper.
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

// Config wraps the existing dmsgserver.Config and adds the runtime
// knobs that previously came from cobra flags rather than the JSON
// file (auth passphrase, pprof, metrics). When loaded from a JSON
// services-block, all fields parse from the same flat object.
type Config struct {
	dmsgserver.Config

	// ConfigPath, when non-empty, is the path to an existing
	// dmsg-server JSON config file. Read at Run() time; values
	// from the file overwrite the inline dmsgserver.Config.
	// Lets services.json blocks reuse the same operator-shipped
	// config the standalone `skywire dmsg server start <path>`
	// already uses.
	ConfigPath string `json:"config_path,omitempty"`

	// AuthPassphrase, when non-empty, is the shared secret a
	// dmsg-server presents to the discovery for "official" server
	// registration. Previously a CLI-only flag.
	AuthPassphrase string `json:"auth_passphrase,omitempty"`
	// PProfMode / PProfAddr — pass-through to dmsgcmdutil.InitPProf.
	PProfMode string `json:"pprof_mode,omitempty"`
	PProfAddr string `json:"pprof_addr,omitempty"`
	// MetricsAddr is the address to expose Prometheus metrics on
	// (empty disables metrics).
	MetricsAddr string `json:"metrics_addr,omitempty"`
}

// dmsgEntryVersion returns the build version to advertise in the dmsg server's
// discovery entry, or "" when the binary carries no meaningful version (dev
// builds) so the entity keeps the "0.0.1" default.
//
// buildinfo.Get() rather than buildinfo.Version(): Get appends the commit, so
// the entry carries the same "v1.3.94-0-659adf35d256" string /health reports
// and every visor shows. Version() alone stops at the release tag, which made
// all nine production servers advertise an identical "v1.3.94-0" and left no
// way to tell from discovery which commit any of them was running — so after a
// dmsg-server fix ships there is no way to see which servers picked it up.
// EntryVersion is dmsgEntryVersion for the server a VISOR folds in on its own
// key, which reached discovery advertising the bare "0.0.1" default because it
// builds its config from dmsg.DefaultServerConfig() and never set one. Six of
// nine production servers read "0.0.1" in `cli mdisc servers` on 2026-09-13,
// so a deployment audit could not tell which of them had picked up a fix —
// the exact failure the comment above describes, from the other direction.
func EntryVersion() string { return dmsgEntryVersion() }

func dmsgEntryVersion() string {
	if v := buildinfo.Get().Version; v != "" && v != "unknown" {
		return v
	}
	return ""
}

// LoadFile reads a standalone dmsg-server JSON config file (the
// existing `skywire dmsg server start /path/to/file.json` shape).
// Returned for callers (the multi-service factory) that want to
// merge file-based config with their inline block fields.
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

// ParseBlock decodes a services.json block into a Config. Tolerant
// of unknown fields (the supervisor's framing keys "type" and "name"
// arrive in the same object).
func ParseBlock(raw []byte) (*Config, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("dmsg-server: parse block: %w", err)
	}
	return &c, nil
}

// New builds a Service from an already-parsed Config. The cobra
// command in cmd/dmsg/dmsg-server/commands/start uses this path
// after mapping flags + --config file into a Config.
func New(cfg *Config, log *logging.Logger) services.Service {
	return &service{cfg: cfg, log: log}
}

type service struct {
	cfg *Config
	log *logging.Logger
}

// Run is the long-lived run loop. Mirrors the previous
// `skywire dmsg server start` cobra Run callback verbatim — same
// HTTP API listener, same dmsg client + dmsghttp + pprof + optional
// route setup-node — but takes its config from the struct rather
// than package-level variables.
func (s *service) Run(ctx context.Context) error {
	// Resolve the underlying dmsgserver.Config: file path wins
	// over inline embedded config when ConfigPath is set, so the
	// services.json block can either embed the full config inline
	// or point at the existing operator-shipped JSON file.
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
		// Advertise the real build version in the server's discovery entry
		// (disc.Entry.Version) instead of the vestigial "0.0.1" protocol
		// constant, so `mdisc servers` / discovery consumers see it. Empty
		// (unknown build) preserves "0.0.1".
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

	// Primary deployment's v6 endpoint goes through SetAdvertisedAddrV6
	// since the existing ListenAndServe contract carries only the v4
	// pAddr. Empty primaryAdvertisedV6 keeps the pre-#1525 behavior
	// (server registers AddressV6="" → discovery omits the field).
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

	// dmsg-over-WebSocket on the MAIN port (unified, the default): unless a
	// SEPARATE ws_address is explicitly configured (e.g. for CDN/wss fronting),
	// serve WS on the same TCP port as raw-dmsg and advertise ws://<advertised>/dmsg.
	// One ip:port carries both, so every server becomes reachable by a browser
	// wasm-visor with no extra port and no discovery topology change. See
	// docs/design/dmsg-server-protocol-unification.md.
	mainWSURL := ""
	var wssHost string      // <DNSLabel>.<suffix> this server's wss advert + built-in TLS use
	var wssAliases []string // the deployment's earlier names for this server, still answered
	if cfg.WSAddress == "" && primaryAdvertised != "" && !strings.HasPrefix(primaryAdvertised, ":") {
		mainWSURL = "ws://" + primaryAdvertised + "/dmsg"
		// wss_domain_suffix: advertise a TLS-fronted wss:// URL self-derived from
		// this server's PK instead of the bare ws://IP, so an HTTPS-served browser
		// wasm-visor can reach it without mixed content. The listener stays plain
		// ws on the main port; a front proxy (Caddy) terminates TLS. We log the
		// exact Caddy line so the operator just pastes it (no label to compute).
		// Suffix precedence: an explicit per-server wss_domain_suffix wins; else
		// fall back to the deployment-wide suffix from the embedded services-config
		// (deployment.Prod.WSSDomainSuffix) — but ONLY for a known fleet server, so a
		// third party running this binary never advertises the deployment's domain
		// for a PK that has no DNS record.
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

	// dmsg-over-WebTransport advert (DEFAULT-ON). WT is HTTP/3-over-QUIC, so it
	// rides the SAME UDP socket as dmsg-over-QUIC (ALPN-demuxed in
	// ServeUnifiedQUIC) — like WS on the main TCP port, it needs no extra port and
	// no discovery topology change. Advertise https://<public host:port>/dmsg (the
	// same host:port as the QUIC/TCP endpoint). An explicit public_address_wt
	// overrides; disable_wt opts out; a bare ":port"/empty advertised address
	// (unknown public endpoint) skips it. A browser prefers this over wss and drops
	// the redundant TLS-over-Noise once the WT session is up.
	// Only default-on the SHARED-socket WT when no explicit WTAddress is set — a
	// server configured with its own separate WT UDP socket keeps that path below.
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

	// Built-in wss (opt-in via ws_tls_address): self-terminate TLS for this
	// server's own <DNSLabel>.<suffix> host via Let's Encrypt autocert, so a dmsg
	// host needs NO external reverse proxy (Caddy). See ServeWSTLS — best-effort,
	// a bind failure leaves the external-front path standing. Requires :443
	// (autocert's TLS-ALPN-01 challenge runs on the serving port); a host with
	// >1 dmsg server, or that already serves :443, uses Caddy.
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

	// dmsg-over-WebSocket on a SEPARATE port (opt-in, for CDN/wss fronting):
	// mutually exclusive with the main-port WS above (the entry carries one
	// AddressWS) — only runs when ws_address is explicitly set. Requires both
	// ws_address (bind) and public_address_ws (advertised URL).
	if cfg.WSAddress != "" && cfg.PublicAddressWS != "" {
		wsLis, werr := net.Listen("tcp", cfg.WSAddress)
		if werr != nil {
			log.WithError(werr).Warnf("dmsg-ws: failed to bind WS listener on %s; serving without WebSocket", cfg.WSAddress)
		} else {
			log.WithField("ws_addr", cfg.WSAddress).WithField("ws_url", cfg.PublicAddressWS).Info("Serving dmsg over WebSocket...")
			go func() {
				// Additive/best-effort, like the WebTransport listener below: a
				// separate-port WS serve failure must NOT tear down the server.
				// cancel() here would cancel runCtx and stop the WHOLE dmsg-server
				// on any WS-listener error, dropping every client's dmsg session.
				// Just log and let this WS endpoint go dark; TCP/QUIC (and the
				// main-port unified WS) keep serving.
				if err := srv.ServeWS(wsLis, cfg.PublicAddressWS); err != nil {
					log.WithError(err).Warn("dmsg-ws: WebSocket serving stopped; continuing without it (TCP/QUIC unaffected)")
				}
				wsLis.Close() //nolint:errcheck,gosec
			}()
		}
	} else if cfg.WSAddress != "" {
		log.Warn("dmsg-ws: ws_address set without public_address_ws; WebSocket disabled (no URL to advertise)")
	}

	// dmsg-over-WebTransport (optional, off by default): bind a UDP socket for
	// the HTTP/3 listener and advertise its public URL + cert hash so a browser
	// can reach this server by bare IP with NO CA-issued certificate (it pins
	// the advertised SHA-256 via serverCertificateHashes). Best-effort and
	// additive: a bind/cert failure leaves TCP/QUIC/WS serving normally.
	// Requires both wt_address (bind) and public_address_wt (advertised URL).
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
				// Additive/best-effort (per the block comment): a WebTransport
				// serve failure must NOT tear down the server — the TCP/QUIC/WS
				// listeners that carry the clients' sessions keep running. Calling
				// cancel() here would cancel runCtx and stop the WHOLE dmsg-server
				// on any WT-listener error, dropping every visor's dmsg session
				// (visor healthchecks then fail). Just log and let WT go dark.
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

// serveDmsgSurfaces stands up the DMSG-side health/pprof endpoints on the
// already-built transit dmsg client and conditionally hosts the integrated
// route setup-node. The discovery clients are already dmsg-only (built in Run
// before the server starts), so there is no discovery upgrade here.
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

// serveRouteSetup hosts the integrated route setup-node on the
// dmsg setup port. Each accepted stream gets its own RPC server
// dispatched to the router.SetupRPCGateway.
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

// serveSetupConns serves each accepted conn on its own goroutine, at most
// maxConcurrentSetups at once. A full set of slots stops the accepting, so
// the listener's backlog absorbs a burst instead of parked goroutines.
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

// newDmsgOnly returns a disc.APIClient that registers + resolves the discovery
// STRICTLY over dmsg, with NO plain-HTTP fallback. dmsgC must be able to
// resolve discPK over dmsg (a direct.Client synthetic entry delegating to the
// transit servers). Mirrors dmsgfirst's primary leg without the fallback
// wrapper, so there is no plain-HTTP egress at all.
func newDmsgOnly(dmsgC *dmsg.Client, discPK cipher.PubKey, log *logging.Logger) disc.APIClient {
	dmsgURL := fmt.Sprintf("http://%s:%d", discPK.Hex(), dmsg.DefaultDmsgHTTPPort)
	tr := dmsghttp.MakeHTTPTransport(context.Background(), dmsgC)
	return disc.NewHTTP(dmsgURL, &http.Client{Transport: tr}, log)
}

// buildTransitDmsg stands up the server's outbound/transit dmsg client before
// the server itself, so the very first (seq-0) registration can ride dmsg. The
// direct client resolves the transit servers (self + per-deployment +
// embedded) AND every discovery PK locally — the discovery PKs as synthetic
// client entries delegating to all transit servers — so the client connects to
// the seed servers directly (no discovery lookup) and can dial each discovery
// through a peer relay. No discovery HTTP is contacted. Returns the dmsg
// client, the direct disc client (reused by the DMSG health/pprof listener),
// and a close func.
func (s *service) buildTransitDmsg(ctx context.Context, deployments []dmsgserver.Deployment, discPKs []cipher.PubKey) (*dmsg.Client, disc.APIClient, func()) {
	cfg := &s.cfg.Config
	log := s.log

	// The transit client (MinSessions:0) connects to ALL servers in this list,
	// INCLUDING itself. Point its OWN entry at the LOOPBACK listener, not the
	// public address: dialing the public address is a NAT hairpin (a container
	// dialing its own external IP:port back into itself), which fails on typical
	// Docker/NAT hosts — so the server held no session for its own co-located
	// transit client, and a remote dial to <serverPK>:80 relayed through THIS
	// server (the discovery-resolved path svc-health uses) found no local client
	// session and timed out (blank version column). Loopback is in-kernel — no
	// NAT, no external port, no hairpin — so the self-session forms and the
	// server can relay its own dmsg-side surfaces (/health, pprof, route-setup)
	// to the co-located transit client. Reachability via the 8 peer servers is
	// unchanged; this only ADDS the local path. Falls back to the public address
	// if LocalAddress has no parseable port.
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
	// Seed the binary's embedded server set, but ONLY for a discovery this server
	// actually serves. This used to add deployment.Prod's entire fleet
	// unconditionally, which meant a private or e2e deployment — whose discovery
	// is its own — opened sessions to the public production servers on every
	// start. Those dials sit on the cold-start path, so on a slow host they
	// competed with the registration this function exists to enable, and they
	// sent traffic outside the deployment besides.
	for _, pk := range discPKs {
		for _, e := range deployment.EmbeddedServersForDiscoveryPK(pk) {
			addServer(e)
		}
	}

	// Resolve self (transit identity) + every discovery PK locally. Giving
	// GetAllEntries the discovery PKs creates a synthetic client entry per
	// discovery delegating to all transit servers, so DialStream(discPK)
	// resolves without a discovery lookup and rides a peer relay.
	keys := append(cipher.PubKeys{cfg.PubKey}, discPKs...)
	dClient := direct.NewClient(direct.GetAllEntries(keys, servers), log)

	conf := &dmsg.Config{MinSessions: 0}
	// Start the transit client WITHOUT blocking on Ready(). A dmsg-server's
	// INBOUND accept loop (bound after this returns) must come up regardless
	// of whether the server's own OUTBOUND transit client has reached a peer
	// yet. In a fleet-wide cold-start every server's transit client dials
	// every other server — all down — so Ready() never fires; blocking here
	// (the old direct.StartDmsg path) gated the listener and produced a
	// CIRCULAR BOOTSTRAP TRAP where no server can be the first to listen, so
	// the whole fleet stays down even though each binary is healthy. Serving
	// in the background lets THIS server accept inbound sessions immediately;
	// its own discovery registration completes the moment any peer (or an
	// inbound visor providing a relay path) appears, which cascades the fleet
	// back up. Mirrors direct.StartDmsg minus the <-Ready() wait.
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
