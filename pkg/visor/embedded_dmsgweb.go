// Package visor pkg/visor/embedded_dmsgweb.go c3-vis-core
// EmbeddedDmsgWeb is `skywire dmsg web` in process, sharing the visor's dmsg client and
// sessions, with Start and Stop over RPC.
package visor

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	dmsgspec "github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/dmsgweb"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Default SOCKS5 listener port — matches `skywire dmsg web` so the two
// surfaces behave identically from a browser's perspective.
const defaultDmsgWebProxyPort = visorconfig.DefaultDmsgWebProxyPort

// dmsgWebReadyWait bounds how long serve() waits for the dmsg client to be
// ready before binding the listener anyway.
const dmsgWebReadyWait = 20 * time.Second

// EmbeddedDmsgWeb holds the runtime state for the visor-hosted
// dmsgweb resolver. Safe for concurrent Start/Stop calls.
type EmbeddedDmsgWeb struct {
	dmsgC    *dmsg.Client
	cfg      *visorconfig.DmsgWebConfig
	log      *logging.Logger
	stats    *dmsgweb.Stats                      // persists across Start/Stop cycles
	localPK  cipher.PubKey                       // this visor's PK, for self-loopback + "self" alias
	selfDial func(port uint16) (net.Conn, error) // in-process serve of a local service port (nil disables loopback)
	// selfDialAs is selfDial presenting remotePK as caller, for the authenticated self view. nil
	// falls back to selfDial.
	selfDialAs func(port uint16, remotePK cipher.PubKey) (net.Conn, error)

	// serviceAliases maps short labels (tpd, ar, sd and others) to service PKs, so
	// http://tpd.dmsg/ works.
	serviceAliases map[string]cipher.PubKey

	// directClient reaches dmsg servers in directServerPKs, which have no discovery client
	// entry. nil disables this.
	directClient *dmsg.Client
	// skynetDial tries skynet before dmsg, set only when the resolver runs under the visor's
	// key.
	skynetDial      func(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error)
	directServerPKs map[cipher.PubKey]struct{}

	// homePage renders home.dmsg and home.skynet; nil keeps the alias list.
	homePage func(suffix string) []byte
	// names resolves contact names; nil when the resolver runs under another key.
	names skynetweb.NameLookup

	// statusProvider serves status hosts such as http://status.dmsg/. nil disables them.
	statusProvider proxystatus.Provider
	// publishLocal and unpublishLocal expose this resolver to the visor's own apps. nil means
	// listener only.
	publishLocal   func(svc appnet.LocalService, serve func(net.Conn))
	unpublishLocal func(port routing.Port)

	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	done      chan struct{}
	parentCtx context.Context // captured so Start() without args still works after construction

	requests *proxystatus.RequestLog
}

func (e *EmbeddedDmsgWeb) setRequestLog(l *proxystatus.RequestLog) { e.requests = l }

// newEmbeddedDmsgWeb builds the resolver, counting stats from now. A zero localPK or nil
// selfDial disables self-loopback.
func newEmbeddedDmsgWeb(parentCtx context.Context, dmsgC, directClient *dmsg.Client, localPK cipher.PubKey, selfDial func(uint16) (net.Conn, error), selfDialAs func(uint16, cipher.PubKey) (net.Conn, error), serviceAliases map[string]cipher.PubKey, directServerPKs map[cipher.PubKey]struct{}, cfg *visorconfig.DmsgWebConfig, log *logging.Logger) *EmbeddedDmsgWeb {
	return &EmbeddedDmsgWeb{
		dmsgC:           dmsgC,
		cfg:             cfg,
		log:             log,
		stats:           dmsgweb.NewStats(),
		localPK:         localPK,
		selfDial:        selfDial,
		selfDialAs:      selfDialAs,
		serviceAliases:  serviceAliases,
		directClient:    directClient,
		directServerPKs: directServerPKs,
		parentCtx:       parentCtx,
	}
}

// Start runs the resolver. It is a no-op if running and errors without a dmsg client.
func (e *EmbeddedDmsgWeb) Start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	if e.dmsgC == nil {
		return fmt.Errorf("dmsgweb: no dmsg client available")
	}
	ctx, cancel := context.WithCancel(e.parentCtx)
	e.cancel = cancel
	e.done = make(chan struct{})
	e.running = true

	go func() {
		defer close(e.done)
		e.serve(ctx)
		e.mu.Lock()
		e.running = false
		e.mu.Unlock()
	}()
	e.log.Info("Embedded dmsgweb started")
	return nil
}

// Stop signals the resolver to shut down and blocks until its
// goroutine returns. Idempotent.
func (e *EmbeddedDmsgWeb) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	cancel := e.cancel
	done := e.done
	e.mu.Unlock()

	cancel()
	<-done
	e.log.Info("Embedded dmsgweb stopped")
	return nil
}

// Running reports whether the resolver goroutine is currently alive.
func (e *EmbeddedDmsgWeb) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Stats returns a snapshot of cumulative counters (across all
// Start/Stop cycles).
func (e *EmbeddedDmsgWeb) Stats() dmsgweb.StatsSnapshot {
	return e.stats.Snapshot()
}

// SetUpstream changes the upstream SOCKS5 address and restarts the
// resolver so the new upstream takes effect immediately.
func (e *EmbeddedDmsgWeb) SetUpstream(addr string) error {
	e.mu.Lock()
	e.cfg.UpstreamSOCKS = addr
	wasRunning := e.running
	e.mu.Unlock()

	if wasRunning {
		if err := e.Stop(); err != nil {
			return fmt.Errorf("stop before upstream change: %w", err)
		}
		return e.Start()
	}
	return nil
}

// SetBind changes the SOCKS5 bind host and restarts the resolver so it takes
// effect immediately. "" = loopback (default); "0.0.0.0"/a LAN IP serves the LAN.
func (e *EmbeddedDmsgWeb) SetBind(addr string) error {
	e.mu.Lock()
	e.cfg.ProxyAddr = addr
	wasRunning := e.running
	e.mu.Unlock()

	if wasRunning {
		if err := e.Stop(); err != nil {
			return fmt.Errorf("stop before bind change: %w", err)
		}
		return e.Start()
	}
	return nil
}

// Upstream returns the current upstream SOCKS5 address.
func (e *EmbeddedDmsgWeb) Upstream() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg.UpstreamSOCKS
}

// ListenAddr returns the SOCKS5 address as serve() resolves it, for the status page.
func (e *EmbeddedDmsgWeb) ListenAddr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return resolverListenAddr(e.cfg.ProxyAddr, uintOrDefault(e.cfg.ProxyPort, defaultDmsgWebProxyPort))
}

// Suffix returns the domain suffix the resolver answers for (".dmsg").
func (e *EmbeddedDmsgWeb) Suffix() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return stringOrDefault(e.cfg.DomainSuffix, dmsgweb.DefaultDomainSuffix)
}

// Aliases returns a copy of the name to PK map that serve() uses.
func (e *EmbeddedDmsgWeb) Aliases() map[string]cipher.PubKey {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]cipher.PubKey, len(e.serviceAliases)+1)
	maps.Copy(out, e.serviceAliases)
	maps.Copy(out, resolverAliasMap(e.cfg.Alias, e.localPK))
	return out
}

func (e *EmbeddedDmsgWeb) serve(ctx context.Context) {
	cfg := dmsgweb.Config{
		DomainSuffix:  stringOrDefault(e.cfg.DomainSuffix, dmsgweb.DefaultDomainSuffix),
		ProxyPort:     uintOrDefault(e.cfg.ProxyPort, defaultDmsgWebProxyPort),
		ProxyAddr:     e.cfg.ProxyAddr,
		UpstreamSOCKS: e.cfg.UpstreamSOCKS,
		UpstreamRules: e.cfg.UpstreamRules,
		Stats:         e.stats,
		Requests:      e.requests,
	}

	// Self-loopback (default on) serves our own PK in process instead of dialing dmsg to
	// ourselves.
	if e.selfDial != nil && (e.cfg.SelfLoopback == nil || *e.cfg.SelfLoopback) {
		cfg.LocalPK = e.localPK
		cfg.SelfLoopback = true
		cfg.SelfDial = e.selfDial
		// Present our own PK so the self view is authenticated, unless self_loopback_authenticated
		// is false.
		if e.selfDialAs != nil && (e.cfg.SelfLoopbackAuthenticated == nil || *e.cfg.SelfLoopbackAuthenticated) {
			localPK := e.localPK
			cfg.SelfDial = func(port uint16) (net.Conn, error) {
				return e.selfDialAs(port, localPK)
			}
		}
	}
	// Canonical service aliases (tpd, ar, rf, …) first, then this visor's own
	// alias on top so a colliding self-alias always wins.
	cfg.Aliases = map[string]cipher.PubKey{}
	maps.Copy(cfg.Aliases, e.serviceAliases)
	maps.Copy(cfg.Aliases, resolverAliasMap(e.cfg.Alias, e.localPK))
	cfg.HomePage = e.homePage
	cfg.Names = e.names
	// Direct-client path for non-discovery dmsg servers.
	cfg.DirectClient = e.directClient
	cfg.DirectServerPKs = e.directServerPKs
	cfg.SkynetDial = e.skynetDial
	// Reserved in-process status host owned by this layer: only status.dmsg is
	// answered here; status.skynet / status.skysocks fall through up the chain.
	cfg.StatusProvider = e.statusProvider
	cfg.StatusSurface = proxystatus.SurfaceDmsg

	// Optional TLS MITM. CA load failure is non-fatal — the
	// resolver continues without MITM and logs the reason.
	if e.cfg.TLSMITM {
		if err := wireDmsgTLSMITM(&cfg, e.cfg, e.log); err != nil {
			e.log.WithError(err).Warn("dmsgweb TLS MITM disabled")
		}
	}

	// Wait a bounded time for dmsg, never blocking the listener bind. Early requests just fail.
	select {
	case <-e.dmsgC.Ready():
	case <-time.After(dmsgWebReadyWait):
		e.log.Warn("dmsgweb: dmsg client not ready within timeout; serving anyway")
	case <-ctx.Done():
		return
	}

	e.log.WithField("socks_port", cfg.ProxyPort).
		WithField("domain", cfg.DomainSuffix).
		WithField("tls_mitm", cfg.TLSMITM).
		Info("Serving dmsgweb resolver")
	// Publish as a local service so this visor's own apps reach the resolver
	// over the data plane they already hold (see embedded_resolver_local.go).
	e.mu.Lock()
	publish, unpublish := e.publishLocal, e.unpublishLocal
	e.mu.Unlock()
	onPublish, cleanup := localPublishHooks(publish, unpublish, cfg.ProxyPort, "dmsg_web", cfg.DomainSuffix)
	cfg.Publish = onPublish
	defer cleanup()

	if err := dmsgweb.Run(ctx, e.log, e.dmsgC, cfg); err != nil && err != context.Canceled {
		e.log.WithError(err).Warn("dmsgweb runtime stopped")
	}
}

func stringOrDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// resolverAliasMap maps the alias, default "skywire", to this visor's PK for both resolvers.
func resolverAliasMap(alias string, localPK cipher.PubKey) map[string]cipher.PubKey {
	if alias == "" {
		alias = "skywire"
	}
	// "home" is the visor too, so home.skynet reaches its directory by any path.
	return map[string]cipher.PubKey{alias: localPK, dmsgweb.HomeAlias: localPK}
}

// serviceAliasMap maps short names (tpd, ar, rf) to the PKs in configured service dmsg://
// URLs, omitting services without one.
func serviceAliasMap(conf *visorconfig.V1) map[string]cipher.PubKey {
	m := map[string]cipher.PubKey{}
	if conf == nil {
		return m
	}
	// add registers the first candidate URL with a dmsg PK, the *Dmsg field first.
	add := func(alias string, candidates ...string) {
		for _, raw := range candidates {
			if pk := dmsgspec.PKFromDmsgURL(raw); !pk.Null() {
				m[alias] = pk
				return
			}
		}
	}
	if conf.Dmsg != nil {
		add("dmsgd", conf.Dmsg.DiscoveryDmsg, conf.Dmsg.Discovery)
	}
	if conf.Transport != nil {
		add("tpd", conf.Transport.DiscoveryDmsg, conf.Transport.Discovery)
		add("ar", conf.Transport.AddressResolverDmsg, conf.Transport.AddressResolver)
	}
	if conf.Routing != nil {
		add("rf", conf.Routing.RouteFinderDmsg, conf.Routing.RouteFinder)
	}
	if conf.Launcher != nil {
		add("sd", conf.Launcher.ServiceDiscDmsg, conf.Launcher.ServiceDisc)
	}
	// Reward system (top-level config fields, not a sub-block).
	add("rewards", conf.RewardSystemDmsg, conf.RewardSystem)

	// Setup nodes are aliased rsn0.. and tsn0... dmsg servers are not, as their /health is on a
	// clearnet port.
	addList := func(prefix string, pks []cipher.PubKey) {
		for i, pk := range pks {
			if pk.Null() {
				continue
			}
			m[fmt.Sprintf("%s%d", prefix, i)] = pk
			if i == 0 {
				m[prefix] = pk
			}
		}
	}
	addList("rsn", conf.EffectiveRouteSetupNodes())
	addList("tsn", conf.EffectiveTransportSetupPKs())
	// dmsg-server aliases (dmsg0..) are added separately from the LIVE server
	// list, not this static config — see dmsgServerAliases / liveDmsgServerEntries.
	return m
}

// liveDmsgServerEntries returns the dmsg servers the clients actually use, not the possibly
// stale config.
func liveDmsgServerEntries(v *Visor) []*dmsgdisc.Entry {
	if v == nil || v.conf == nil || v.conf.Dmsg == nil {
		return nil
	}
	// Pass nil to get only the cache, or a merge with config would bring back decommissioned
	// PKs.
	if v.dmsgServersCache != nil {
		if live := v.dmsgServersCache.MergePreferringCache(nil); len(live) > 0 {
			return live
		}
	}
	// Bootstrap fallback: empty cache (fresh visor, before the first refresh).
	return v.conf.Dmsg.ResolvedServers()
}

// dmsgServerAliases builds dmsg0.. aliases sorted by PK, and the direct-dial set since
// servers have no discovery client entry.
func dmsgServerAliases(servers []*dmsgdisc.Entry) (map[string]cipher.PubKey, map[cipher.PubKey]struct{}) {
	pks := make([]cipher.PubKey, 0, len(servers))
	for _, e := range servers {
		if e == nil || e.Static.Null() {
			continue
		}
		pks = append(pks, e.Static)
	}
	slices.SortFunc(pks, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
	aliases := make(map[string]cipher.PubKey, len(pks))
	set := make(map[cipher.PubKey]struct{}, len(pks))
	for i, pk := range pks {
		aliases[fmt.Sprintf("dmsg%d", i)] = pk
		set[pk] = struct{}{}
	}
	return aliases, set
}

// resolverAliasesAndDmsgServers returns the full alias map, with live dmsg servers, and the
// direct-dial PK set.
func resolverAliasesAndDmsgServers(v *Visor) (map[string]cipher.PubKey, map[cipher.PubKey]struct{}) {
	aliases := serviceAliasMap(v.conf)
	dmsgAliases, set := dmsgServerAliases(liveDmsgServerEntries(v))
	maps.Copy(aliases, dmsgAliases)
	return aliases, set
}

func uintOrDefault(v, d uint) uint {
	if v == 0 {
		return d
	}
	return v
}

// initEmbeddedDmsgWeb builds the runtime even when disabled, so the UI can enable it without
// a restart.
func initEmbeddedDmsgWeb(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.conf == nil || v.conf.DmsgWeb == nil {
		log.Debug("dmsg_web section absent; not constructing resolver")
		return nil
	}
	if v.dmsgC == nil {
		log.Warn("dmsg_web configured but dmsg client not available; skipping")
		return nil
	}

	// Do not block on v.dmsgC.Ready() here. The boot context can expire and the app never
	// registers, so serve() does the wait.

	// Without an explicit upstream, chain dmsgweb to skynetweb so one browser proxy covers both.
	cfg := v.conf.DmsgWeb
	if cfg.UpstreamSOCKS == "" && v.conf.SkynetWeb != nil {
		cfg.UpstreamSOCKS = fmt.Sprintf("127.0.0.1:%d",
			uintOrDefault(v.conf.SkynetWeb.ProxyPort, defaultSkynetWebProxyPort))
		log.WithField("upstream", cfg.UpstreamSOCKS).
			Info("Auto-chaining dmsgweb → skynetweb for unified proxy")
	}

	// Use the configured key if set. On failure fall back to the visor's identity and log it, as
	// the survey whitelist is keyed on it.
	resolverC, resolverPK := v.dmsgC, v.conf.PK
	if guest, guestPK, err := v.dmsgWebGuestClient(ctx, "dmsg_web", cfg, log); err != nil {
		log.WithError(err).Error("dmsg_web secret_key configured but its client could not be attached; " +
			"falling back to the visor's identity")
	} else if guest != nil {
		resolverC, resolverPK = guest, guestPK
	}

	aliases, dmsgSet := resolverAliasesAndDmsgServers(v)
	runtime := newEmbeddedDmsgWeb(ctx, resolverC, v.dmsgDC, resolverPK, v.services.SelfDial, v.services.SelfDialAs, aliases, dmsgSet, cfg, log)
	v.wireLocalResolverPublish(runtime)
	v.wireResolverRequests(runtime)
	runtime.statusProvider = v.proxyStatusProvider()
	if resolverC == v.dmsgC {
		runtime.skynetDial = v.dmsgWebSkynetDial
		runtime.homePage = v.homePage
		runtime.names = v.contactNameLookup
	}
	v.initLock.Lock()
	v.embeddedDmsgWeb = runtime
	v.initLock.Unlock()

	// Register as an Internal app (#2775) with RestartPolicy Never, so `app stop` is not undone
	// by a restart.
	launcher.RegisterApp(skyenvDmsgWebApp, buildDmsgWebAppFunc(runtime, log))
	return nil
}

// skyenvDmsgWebApp is the launcher name of the embedded dmsgweb proxy.
const skyenvDmsgWebApp = "dmsgweb"

// buildDmsgWebAppFunc wraps the runtime as an AppFunc that does the IPC handshake, Start and
// Stop.
func buildDmsgWebAppFunc(rt *EmbeddedDmsgWeb, log *logging.Logger) appcommon.AppFunc {
	return func(ctx context.Context, _ []string) error {
		appCl := app.NewClient(nil)
		defer appCl.Close()
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStarting)
		if err := rt.Start(); err != nil {
			log.WithError(err).Warn("dmsgweb Start failed")
			appCl.SetErrorOrLog(err)
			return err
		}
		appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)
		<-ctx.Done()
		if err := rt.Stop(); err != nil {
			log.WithError(err).Warn("dmsgweb Stop failed")
		}
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
		return nil
	}
}

// dmsgWebGuestClient builds a RelayOnly, NoRegister client when dmsg_web.secret_key is set,
// else returns nils. name labels its logs.
func (v *Visor) dmsgWebGuestClient(ctx context.Context, name string, cfg *visorconfig.DmsgWebConfig, log *logging.Logger) (*dmsg.Client, cipher.PubKey, error) {
	if cfg == nil || cfg.SecretKey == nil || *cfg.SecretKey == (cipher.SecKey{}) {
		return nil, cipher.PubKey{}, nil
	}
	sk := *cfg.SecretKey
	pk, err := sk.PubKey()
	if err != nil {
		return nil, cipher.PubKey{}, fmt.Errorf("invalid %s secret_key: %w", name, err)
	}

	glog := v.MasterLogger().PackageLogger(name + "_identity")
	guest := dmsg.NewClient(pk, sk, direct.NewClient(nil, glog), &dmsg.Config{
		MinSessions: 1,
		RelayOnly:   true,
		NoRegister:  true,
		ClientType:  "resolver",
	})
	guest.SetLogger(glog)

	if err := dmsg.AttachInProcess(ctx, v.dmsgC, guest, skyenv.DmsgRelayPort, nil); err != nil {
		_ = guest.Close() //nolint:errcheck
		return nil, cipher.PubKey{}, err
	}
	go guest.Serve(ctx)
	v.pushCloseStack(name+"_identity", guest.Close)

	log.WithField("resolver", name).WithField("resolver_pk", pk).WithField("host_pk", v.conf.PK).
		Info("Resolver running under its own dmsg identity, attached in-process to this visor")
	return guest, pk, nil
}

// SetUpstreamRules replaces the per-domain upstream rules and restarts the
// resolver so they take effect immediately. Pass nil to clear them.
func (e *EmbeddedDmsgWeb) SetUpstreamRules(rules []proxyroute.Rule) error {
	e.mu.Lock()
	e.cfg.UpstreamRules = rules
	wasRunning := e.running
	e.mu.Unlock()

	if wasRunning {
		if err := e.Stop(); err != nil {
			return fmt.Errorf("stop before upstream rules change: %w", err)
		}
		return e.Start()
	}
	return nil
}

// UpstreamRules returns the current per-domain upstream rules.
func (e *EmbeddedDmsgWeb) UpstreamRules() []proxyroute.Rule {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]proxyroute.Rule(nil), e.cfg.UpstreamRules...)
}
