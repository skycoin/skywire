// Package visor pkg/visor/init_dmsg.go c3-vis-core
// init_dmsg.go contains DMSG initialization logic.
package visor

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	dmsgmetrics "github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgctrl"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/services/dmsgsrv"
	"github.com/skycoin/skywire/pkg/skyenv"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/util/osutil"
	"github.com/skycoin/skywire/pkg/util/pathutil"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/visor/visorcore"
	"github.com/skycoin/skywire/pkg/wasmhv/execwasm"
)

func initDmsgHTTP(ctx context.Context, v *Visor, _ *logging.Logger) error {
	var keys cipher.PubKeys
	// Prefer cached dmsg server addresses over skywire.json, which can be stale.
	// ResolvedServers unions the top-level list with each discovery's own.
	configured := v.conf.Dmsg.ResolvedServers()
	if v.dmsgServersCache != nil && !v.conf.Dmsg.Primary().ServersOnly {
		configured = v.dmsgServersCache.MergePreferringCache(configured)
	}
	log := v.MasterLogger().PackageLogger("dmsg_http")
	// --dmsg-server pins dmsgDC here. dmsgC is pinned by dmsg.Client.serve() through the
	// "dmsgServer" context value.
	if v.opts.DmsgServer != "" {
		var pinned []*dmsgdisc.Entry
		if v.opts.DmsgServerAddr != "" {
			// For pk@host:port, build the entry from the flag, so a bootstrap visor without cached
			// servers or discovery still works.
			var pk cipher.PubKey
			if err := pk.Set(v.opts.DmsgServer); err != nil {
				log.WithError(err).WithField("dmsg_server", v.opts.DmsgServer).
					Error("--dmsg-server: invalid public key; dmsg-http will be unavailable")
			} else {
				pinned = []*dmsgdisc.Entry{{
					Static: pk,
					Server: &dmsgdisc.Server{Address: v.opts.DmsgServerAddr},
				}}
				log.WithField("dmsg_server", v.opts.DmsgServer).
					WithField("addr", v.opts.DmsgServerAddr).
					Info("--dmsg-server pk@host:port: skipping discovery for dmsg-http")
			}
		} else {
			for _, e := range configured {
				if e != nil && e.Static.Hex() == v.opts.DmsgServer {
					pinned = []*dmsgdisc.Entry{e}
					break
				}
			}
			if len(pinned) == 0 {
				log.WithField("dmsg_server", v.opts.DmsgServer).
					Warn("--dmsg-server PK not in configured/cached servers; dmsg-http will be unavailable")
			}
		}
		configured = pinned
	}
	servers := shuffleServers(configured)

	if len(servers) == 0 {
		// With no servers, use the embedded set so v.dClient is never nil. A nil one crashes
		// startup or recurses into a stack overflow on the first resolve.
		servers = shuffleServers(deployment.Prod.ToDiscEntries())
		if len(servers) == 0 {
			// Truly nothing embedded (e.g. an empty-keyring build); leaving
			// dClient nil is unavoidable, but downstream nil-guards must hold.
			return nil
		}
		log.WithField("count", len(servers)).
			Warn("no configured/cached dmsg servers; seeding direct client from embedded deployment set")
	}

	keys = append(keys, v.conf.PK)
	// Deployment services do not register in discovery, so add their PKs with synthetic
	// entries delegating to all servers.
	keys = append(keys, v.dmsgServicePKs()...)
	entries := direct.GetAllEntries(keys, servers)
	dClient := direct.NewClient(entries, v.MasterLogger().PackageLogger("dmsg_http:direct_client"))

	// Set dClient immediately for direct discovery access.
	v.initLock.Lock()
	v.dClient = dClient
	v.initLock.Unlock()

	// Do not start a second dmsg client here. Servers keep one session per PK, so two clients
	// with the visor PK evict each other constantly (#3035).
	return nil
}

func shuffleServers(in []*dmsgdisc.Entry) []*dmsgdisc.Entry {
	n := len(in)
	for i := n - 1; i > 0; i-- {
		jBig, err := crand.Int(crand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			panic(err)
		}
		j := int(jBig.Int64())
		in[i], in[j] = in[j], in[i]
	}
	return in
}

func initDmsg(ctx context.Context, v *Visor, log *logging.Logger) (err error) {
	if v.conf.Dmsg == nil {
		return fmt.Errorf("cannot initialize dmsg: empty configuration")
	}

	// The top-level Discovery mirrors Deployments[0]. The other deployments are attached in
	// dmsgc.New.
	primary := v.conf.Dmsg.Discovery
	primaryDmsg := v.conf.Dmsg.DiscoveryDmsg

	// The discovery URL is now chosen in dmsgc.New (Discovery || DiscoveryDmsg).
	_ = primary // discovery URL selection now lives in dmsgc.New (Discovery || DiscoveryDmsg)
	_ = primaryDmsg
	dmsgConf := *v.conf.Dmsg

	// Merge cached addresses here as initDmsgHTTP does, because dmsgc.New pre-seeds them and
	// a stale config address would be dialed for the whole process.
	if v.dmsgServersCache != nil && !v.conf.Dmsg.Primary().ServersOnly {
		dmsgConf.Servers = v.dmsgServersCache.MergePreferringCache(dmsgConf.Servers)
		if len(dmsgConf.Deployments) > 0 {
			deps := make([]dmsgc.Deployment, len(dmsgConf.Deployments))
			copy(deps, dmsgConf.Deployments)
			for i := range deps {
				deps[i].Servers = v.dmsgServersCache.MergePreferringCache(deps[i].Servers)
			}
			dmsgConf.Deployments = deps
		}
	}
	// A pinned server gets sessions_count=1 to avoid useless retries. Deployments is
	// deep-copied so the override does not leak into v.conf.Dmsg.
	if v.opts.DmsgServer != "" {
		if len(dmsgConf.Deployments) > 0 {
			deps := make([]dmsgc.Deployment, len(dmsgConf.Deployments))
			copy(deps, dmsgConf.Deployments)
			deps[0].SessionsCount = 1
			dmsgConf.Deployments = deps
		}
		dmsgConf.SessionsCount = 1
		log.WithField("dmsg_server", v.opts.DmsgServer).
			Info("--dmsg-server set: forcing dmsg.sessions_count=1")
	}

	// One dmsg client, with its dmsg-HTTP transport wired after it is built. No request is
	// made before Serve, and seeded entries resolve from v.dClient.
	httpC := &http.Client{}
	directOnly := v.conf.Dmsg != nil && v.conf.Dmsg.DirectOnly
	dmsgC := dmsgc.New(v.conf.PK, v.conf.SK, dmsgSessionCallbacks(v.ebc), &dmsgConf, httpC, v.dClient, directOnly, v.MasterLogger())
	selfOnly := dmsgConf.Server != nil && dmsgConf.Server.Enabled && dmsgConf.Server.ConfigPath == "" &&
		!dmsgc.SkipSelfServer(v.conf.PK, &dmsgConf)
	// skynet carrier: seeded "skynet://<pk>:70" server entries are dialed as a
	// skywire route to that visor's dmsg relay (init_dmsg_relay.go).
	dmsgC.SetSessionDialer(skynetSessionDialer)
	dmsgTr := dmsghttp.MakeHTTPTransport(ctx, dmsgC)
	// dmsg does not loop back, so requests for the visor's own key are served in-process as
	// that key, which its whitelists carry.
	dmsgTr.SetSelfDialer(v.conf.PK, func(port uint16) (net.Conn, error) {
		return v.services.SelfDialAs(port, v.conf.PK)
	})
	httpC.Transport = dmsgTr

	wg := new(sync.WaitGroup)
	wg.Go(func() {
		dmsgC.Serve(ctx)
	})

	v.pushCloseStack("dmsg", func() error {
		if err := dmsgC.Close(); err != nil {
			return err
		}
		wg.Wait()
		return nil
	})

	// A session can bootstrap on a lesser carrier, so re-dial toward the preferred one. It is
	// a no-op unless wt is preferred over ws.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n := dmsgC.UpgradeBrowserSessions(); n > 0 {
					log.WithField("sessions", n).Info("dmsg: converged sessions to the preferred carrier (wss→wt)")
				}
			}
		}
	}()

	v.initLock.Lock()
	v.dmsgC = dmsgC
	v.dmsgDC = dmsgC // single client: dmsgDC consumers (router, resolver, vpn) ride dmsgC
	v.dmsgHTTP = httpC
	v.dmsgSelfOnly = selfOnly
	v.initLock.Unlock()
	// The other half of the skynet carrier: serve attached peers as a dmsg relay.
	v.initDmsgRelay(ctx, dmsgC)
	// The local relay over a unix socket, see init_dmsg_relay_local.go. It binds nothing
	// without config.
	v.initLocalDmsgRelay(ctx, dmsgC)
	go v.nominateRelayPeers(ctx, dmsgC, log)
	select {
	case <-v.dmsgHTTPReady:
	default:
		close(v.dmsgHTTPReady)
	}

	// Wait for dmsg so dependents do not fall back to HTTP early. With --dmsg-server, abort
	// after too many pinned failures instead of continuing.
	const dmsgInitTimeout = 30 * time.Second
	switch {
	case selfOnly || ownFileServerOnly(&dmsgConf):
		// The only server is this visor's own, which starts after this stage.
		log.Info("DMSG: this visor's own dmsg server is its only one; not waiting for the client")
	case v.opts.DmsgServer != "":
		maxAttempts := v.opts.DmsgServerMaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = 5
		}
		log.WithField("dmsg_server", v.opts.DmsgServer).
			WithField("max_attempts", maxAttempts).
			Info("--dmsg-server set: waiting for pinned server (will abort after max attempts)")
		ticker := time.NewTicker(1 * time.Second)
	pinnedWait:
		for {
			select {
			case <-dmsgC.Ready():
				log.Info("DMSG client connected and ready.")
				break pinnedWait
			case <-ctx.Done():
				ticker.Stop()
				return ctx.Err()
			case <-ticker.C:
				if attempts := dmsgC.PinnedFailureCount(); attempts >= int64(maxAttempts) {
					ticker.Stop()
					log.WithField("dmsg_server", v.opts.DmsgServer).
						WithField("attempts", attempts).
						WithField("max_attempts", maxAttempts).
						Error("--dmsg-server pinned but unreachable; aborting startup")
					return fmt.Errorf("dmsg server %s (from --dmsg-server) unreachable after %d attempts", v.opts.DmsgServer, attempts)
				}
			}
		}
		ticker.Stop()
	default:
		select {
		case <-dmsgC.Ready():
			log.Info("DMSG client connected and ready.")
		case <-time.After(dmsgInitTimeout):
			log.Warn("DMSG client not ready after timeout, continuing (services may fall back to HTTP)")
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// Seed service entries before installing the dmsg-only disc client, or dialing the
	// discovery's PK recurses until the stack overflows.
	v.seedDmsgServiceEntries(dmsgC, log)

	// dmsgc.New already wired the disc to register over this client's own dmsg-HTTP.

	// Follow the services config by CXO feed, with an hourly dmsg-HTTP refresh as fallback.
	go v.startConfCXOSubscriber(ctx)
	go v.startConfigRefresh(ctx) //nolint:errcheck,gosec

	// Refresh the dmsg-servers cache so the next bootstrap uses live addresses.
	if v.dmsgServersCache != nil && !v.conf.Dmsg.Primary().ServersOnly {
		refreshURL := v.conf.Dmsg.Discovery
		if refreshURL == "" {
			refreshURL = v.conf.Dmsg.DiscoveryDmsg
		}
		if refreshURL != "" {
			go v.refreshDmsgServersCacheLoop(ctx, refreshURL, httpC)
		}
	}

	return nil
}

// dmsgServersCacheRefreshInterval is long, since the cache only seeds the next start and
// each refresh costs dmsg discovery a handshake.
const dmsgServersCacheRefreshInterval = 30 * time.Minute

// upgradeDmsgDiscToDmsgOnly makes dmsgC register and resolve discovery over dmsg only.
// primaryDmsgC must not be dmsgC itself, or every Entry() lookup recurses.
func upgradeDmsgDiscToDmsgOnly(dmsgC *dmsg.Client, primaryDmsgC *dmsg.Client, conf *dmsgc.DmsgConfig, log *logging.Logger) {
	if conf == nil || primaryDmsgC == nil {
		return
	}
	deployments := conf.AllDeployments()
	if len(deployments) == 0 {
		return
	}
	dmsgHTTPClient := &http.Client{Transport: dmsghttp.MakeHTTPTransport(context.Background(), primaryDmsgC)}
	upgraded := make([]dmsgdisc.APIClient, len(deployments))
	anyUpgraded := false
	for i, d := range deployments {
		pk := dmsgboot.PKFromDmsgURL(d.DiscoveryDmsg)
		if pk == (cipher.PubKey{}) {
			upgraded[i] = dmsgdisc.NewHTTP(d.Discovery, &http.Client{}, log)
			continue
		}
		dmsgURL := fmt.Sprintf("http://%s:%d", pk.Hex(), dmsg.DefaultDmsgHTTPPort)
		upgraded[i] = dmsgdisc.NewHTTP(dmsgURL, dmsgHTTPClient, log)
		anyUpgraded = true
		log.WithField("pk", pk).Info("dmsg discovery client upgraded to dmsg-only (no HTTP fallback)")
	}
	if !anyUpgraded {
		return
	}
	dmsgC.SetDiscoveryClients(upgraded)
}

func (v *Visor) refreshDmsgServersCacheLoop(ctx context.Context, discURL string, httpC *http.Client) {
	cacheLog := v.MasterLogger().PackageLogger("dmsg_servers_cache")
	dc := dmsgdisc.NewHTTP(discURL, httpC, cacheLog)
	refresh := func() {
		entries, err := dc.AllServers(ctx)
		if err != nil {
			cacheLog.WithError(err).Debug("Skipping cache refresh (dmsgd error)")
			return
		}
		if err := v.dmsgServersCache.Replace(entries); err != nil {
			cacheLog.WithError(err).Warn("Failed to write dmsg-servers cache file")
			return
		}
		cacheLog.WithField("count", len(entries)).Debug("dmsg-servers cache refreshed")
	}
	refresh()
	t := time.NewTicker(dmsgServersCacheRefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}

// dmsgServicePKs returns the service PKs from the config's dmsg:// URLs, using embedded
// defaults for missing fields so minimal configs still seed every service.
func (v *Visor) dmsgServicePKs() cipher.PubKeys {
	// Use the visorcore derivation shared with the wasm visor so they cannot drift. Route
	// setup nodes are seeded separately here.
	return visorcore.DmsgServicePKs(visorcore.ResolveServices(v.conf))
}

// seedDmsgServiceEntries caches synthetic entries for deployment services, delegated to
// all known servers (embedded set if the config has none).
func (v *Visor) seedDmsgServiceEntries(dmsgC *dmsg.Client, log *logging.Logger) {
	var serverPKs []cipher.PubKey
	for _, srv := range v.conf.Dmsg.Servers {
		serverPKs = append(serverPKs, srv.Static)
	}
	if len(serverPKs) == 0 {
		for _, srv := range dmsg.Prod.DmsgServers {
			serverPKs = append(serverPKs, srv.Static)
		}
	}
	if len(serverPKs) == 0 {
		return
	}
	// A visor whose only server is its own seeds that server, so its client can
	// dial it before discovery lists it. Elsewhere discovery has the entries.
	servers := map[cipher.PubKey]*dmsgdisc.Entry{}
	for _, srv := range v.conf.Dmsg.Servers {
		if v.dmsgSelfOnly && srv != nil && srv.Server != nil {
			servers[srv.Static] = srv
		}
	}
	for pk, srv := range servers {
		dmsgC.SeedEntryCache(pk, srv)
	}
	pks := v.dmsgServicePKs()
	for _, pk := range pks {
		entry := &dmsgdisc.Entry{Static: pk}
		// The visor's own key is both a service and the server, often several
		// services: every entry for it keeps both roles.
		if srv, ok := servers[pk]; ok {
			cp := *srv
			entry = &cp
		}
		entry.Client = &dmsgdisc.Client{DelegatedServers: serverPKs}
		dmsgC.SeedEntryCache(pk, entry)
	}
	if len(pks) > 0 {
		log.WithField("count", len(pks)).Info("Seeded DMSG entry cache with deployment service PKs")
	}
}

func initDmsgCtrl(ctx context.Context, v *Visor, _ *logging.Logger) error {
	dmsgC := v.dmsgC
	if dmsgC == nil {
		return nil
	}

	// DMSG should already be ready (initDmsg waits for it).
	// Initialize the transport manager's DMSG client.
	logger := dmsgC.Logger()
	logger.Debug("Initializing DMSG transport client...")
	v.tpM.InitDmsgClient(ctx, dmsgC)

	// WebRTC signals over dmsg, so its client starts only now. InitClient also starts the
	// listener, so browser visors can dial in.
	if v.hidesAddress() {
		// An answer to a WebRTC offer carries this host's addresses.
		logger.Info("WebRTC transport is not started: this visor hides its address")
	} else {
		logger.Info("Initializing WebRTC transport client...")
		v.tpM.InitClient(ctx, tptypes.WEBRTC, 0)
	}

	// Accept dmsgctrl streams and drain the channel so the listener does not block.
	cl, err := dmsgC.Listen(skyenv.DmsgCtrlPort)
	if err != nil {
		return err
	}
	v.pushCloseStack("dmsgctrl", cl.Close)

	ctrlCh := dmsgctrl.ServeListener(cl, 16)
	go func() {
		for ctrl := range ctrlCh {
			// Each control is already self-serving via ctrl.serve().
			// We just hold a reference so the GC doesn't collect it prematurely.
			_ = ctrl
		}
	}()

	// Skynet mirror at the same port.
	goServeSkynetMirror(ctx, v.conf.PK, skyenv.DmsgCtrlPort, "dmsgctrl", logger,
		func(lis net.Listener) {
			ch := dmsgctrl.ServeListener(lis, 16)
			go func() {
				<-ctx.Done()
				if err := lis.Close(); err != nil {
					logger.WithError(err).Debug("Failed to close skynet dmsgctrl listener")
				}
			}()
			for ctrl := range ch {
				_ = ctrl
			}
		})
	return nil
}

func initDmsgHTTPLogServer(ctx context.Context, v *Visor, _ *logging.Logger) error {
	dmsgC := v.dmsgC
	if dmsgC == nil {
		return fmt.Errorf("cannot initialize dmsg log server: dmsg not configured")
	}
	logger := v.MasterLogger().PackageLogger("dmsghttp_logserver")

	// The request log goes to the visor's log output, which is the tab of an
	// in-process visor, not the process's stdout.
	var requestLog io.Writer
	if v.MasterLogger().GetLevel() == logging.DebugLevel || v.MasterLogger().GetLevel() == logging.TraceLevel {
		requestLog = v.MasterLogger()
	}

	// Own PK, hypervisors and pty whitelist get the full log surface. The survey whitelist
	// gets only the survey, never logs or heap dumps.
	fullPKs := []cipher.PubKey{v.conf.PK}
	if v.conf.Hypervisors != nil {
		fullPKs = append(fullPKs, v.conf.Hypervisors...)
	}
	if v.conf.Pty != nil && v.conf.Pty.Whitelist != nil {
		fullPKs = append(fullPKs, v.conf.Pty.Whitelist...)
	}
	surveyPKs := v.conf.EffectiveSurveyWhitelist()

	lsAPI := logserver.New(logger, v.conf.LocalPath, "", fullPKs, surveyPKs, &v.survey.data, requestLog)

	// Set visor as health stats provider for /health endpoint
	lsAPI.SetHealthStatsProvider(v)
	// GET /transports: the signed transport list, for callers over a transport.
	lsAPI.SetTransportListProvider(v)
	lsAPI.SetReachCardProvider(v)
	lsAPI.SetWasmModule(execwasm.DefaultPath())
	// /debug/loglevel: whitelisted keys can turn on debug logging for a
	// while. Only on this whitelisted surface, never on the localhost one.
	lsAPI.SetLogLevelController(v)
	// Self-identify on /health and the landing page: PK + dmsg listen
	// address (the log server's own dmsg port, where this surface is served).
	dmsgAddr := fmt.Sprintf("%s:%d", v.conf.PK.Hex(), visorconfig.DmsgHTTPPort)
	lsAPI.SetIdentity(v.conf.PK.Hex(), dmsgAddr)

	// Store the log server API reference for public autocheck to use later
	v.initLock.Lock()
	v.logServer.api = lsAPI
	if len(v.conf.EmbeddedServices) > 0 {
		lsAPI.SetStatusPage(v.statusBoard())
	}
	lsAPI.SetVisorStatusPage(http.HandlerFunc(v.serveVisorStatus), v.configuredHypervisors)
	v.initLock.Unlock()

	// The dmsg HTTP port serves one mux: the log server at / and any
	// embedded deployment service under its prefix (init_embedded_services.go).
	mux := http.NewServeMux()
	mux.Handle("/", lsAPI)
	// The visor's skychat, for its hypervisors' Chat tab.
	mux.HandleFunc(skychatHypervisorPath, v.skychatHypervisorServe)
	v.dmsgHTTPMux = mux

	// Register the same mux for skynet, so both serve identically without a TCP bounce.
	v.services.Register(visorconfig.DmsgHTTPPort, "log_server", HTTPHandler(mux, logger))
	logger.WithField("port", visorconfig.DmsgHTTPPort).Info("Registered log server in service registry")

	// Wire the service catalog so /services on the log server shows
	// what ports are available for skynet forwarding.
	lsAPI.SetServiceLister(v.services)
	lsAPI.SetForwardedPortLister(v.forwardedPorts)
	lsAPI.SetAccessLog(v.forwardAccess)
	lsAPI.SetHomePage(v.homePageFor)
	// Related nodes (managed visors + configured hypervisors) — shown as
	// links to authenticated callers on the landing page.
	lsAPI.SetRelatedNodesProvider(v)

	// Serve the pty web terminal at /pty with the dmsgpty whitelist. It dials the local CLI
	// socket if set, else its own dmsg client.
	if v.conf.Pty != nil {
		var ptyDialer pty.UIDialer
		if v.conf.Pty.CLINet != "" {
			ptyDialer = pty.NetUIDialer(v.conf.Pty.CLINet, v.conf.Pty.CLIAddr)
		} else {
			ptyDialer = pty.DmsgUIDialer(dmsgC, dmsg.Addr{PK: v.conf.PK, Port: skyenv.DmsgPtyPort})
		}
		ptyUI := pty.NewUI(ptyDialer, pty.DefaultUIConfig())
		ptyHandler := ptyUI.Handler(map[string][]string{
			"update": visorconfig.UpdateCommand(),
		})
		// Gate /pty on the same live whitelist as the dmsgpty host.
		lsAPI.SetPtyHandler(v.peerSessionHandler(ptyHandler), v.unlimitedOnly(v.ptyWhitelist))
		logger.Info("Mounted /pty on logserver (gated by the pty whitelist)")
	}

	// Mount the website handler for port 80 — rewards UI if configured,
	// otherwise the forwarded-port reverse proxy if one is registered.
	v.refreshWebsiteHandler(logger)

	lis, err := dmsgC.Listen(visorconfig.DmsgHTTPPort)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		if err := lis.Close(); err != nil {
			logger.WithError(err).Error("Failed to close DMSG HTTP listener")
		}
	}()

	logger.WithField("dmsg_addr", fmt.Sprintf("dmsg://%v", lis.Addr().String())).
		Debug("Serving...")
	// Increased timeouts for dmsg latency characteristics
	// DMSG has higher latency than direct TCP due to multi-hop routing
	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(logger),
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		Handler:           mux,
		ConnContext:       connTransportContext,
	}

	wg := new(sync.WaitGroup)

	wg.Go(func() {
		err = srv.Serve(lis)
		if errors.Is(err, dmsg.ErrEntityClosed) {
			return
		}
		if errors.Is(err, http.ErrServerClosed) {
			return
		}
		if err != nil {
			logger.WithError(err).Error("Logserver exited with error.")
		}
	})

	// Skynet mirror of the HTTP log server, with the same http.Server.
	goServeSkynetMirror(ctx, v.conf.PK, visorconfig.DmsgHTTPPort, "dmsg_http", logger,
		func(skyLis net.Listener) {
			if err := srv.Serve(skyLis); err != nil &&
				!errors.Is(err, http.ErrServerClosed) &&
				!errors.Is(err, dmsg.ErrEntityClosed) &&
				!errors.Is(err, net.ErrClosed) {
				logger.WithError(err).Debug("Skynet logserver exited")
			}
		})

	v.pushCloseStack("dmsghttp.logserver", func() error {
		// Graceful shutdown
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.WithError(err).Warn("HTTP server shutdown error")
		}
		wg.Wait()
		return nil
	})

	// The localhost listener has no whitelist or password, so LocalDisabled turns it off.
	// Without LocalAddr it binds :0.
	localAddr := ""
	if v.conf.LogServer != nil && !v.conf.LogServer.LocalDisabled {
		localAddr = v.conf.LogServer.LocalAddr
		if localAddr == "" {
			localAddr = "localhost:0" // auto-assign
		}
	}
	if localAddr != "" {
		logger.WithField("local_addr", localAddr).Info("Starting localhost log server")

		// Create a separate API without whitelist authentication for localhost
		localAPI := logserver.New(logger, v.conf.LocalPath, "", nil, nil, &v.survey.data, requestLog)

		// Set visor as health stats provider for /health endpoint
		localAPI.SetHealthStatsProvider(v)
		localAPI.SetIdentity(v.conf.PK.Hex(), dmsgAddr)

		// Store the localhost API for potential future use
		v.logServer.localAPI = localAPI

		localLis, err := net.Listen("tcp", localAddr)
		if err != nil {
			logger.WithError(err).WithField("local_addr", localAddr).Warn("Failed to start localhost log server")
		} else {
			// Capture the actual bound address (important when
			// localAddr was ":0" for auto-assignment).
			boundAddr := localLis.Addr().String()
			logger.WithField("bound_addr", boundAddr).Info("Localhost log server bound")

			// Do not register this for skynet forwarding. It has no whitelist and would expose logs
			// and pprof to any peer.

			localSrv := &http.Server{
				ErrorLog:          logging.NewStdLogger(logger),
				ReadTimeout:       5 * time.Second,
				WriteTimeout:      30 * time.Second,
				IdleTimeout:       60 * time.Second,
				ReadHeaderTimeout: 5 * time.Second,
				Handler:           localPagesGuard(localAPI),
			}

			localWg := new(sync.WaitGroup)

			localWg.Go(func() {
				if err := localSrv.Serve(localLis); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logger.WithError(err).Error("Localhost logserver exited with error")
				}
			})

			v.pushCloseStack("localhost.logserver", func() error {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := localSrv.Shutdown(shutdownCtx); err != nil {
					logger.WithError(err).Warn("Localhost HTTP server shutdown error")
				}
				localWg.Wait()
				return nil
			})

			logger.WithField("local_addr", localAddr).Info("Localhost log server started")
		}
	}

	return nil
}

// connTransportContext names what carried conn, for the access lines.
func connTransportContext(ctx context.Context, conn net.Conn) context.Context {
	if _, ok := conn.RemoteAddr().(dmsg.Addr); ok {
		return logserver.WithTransportName(ctx, "dmsg")
	}
	return logserver.WithTransportName(ctx, "skynet")
}

func initDmsgTrackers(_ context.Context, v *Visor, _ *logging.Logger) error {
	dmsgC := v.dmsgC

	dtm := dmsgtracker.NewDmsgTrackerManager(v.MasterLogger(), dmsgC, 0, 0)
	v.pushCloseStack("dmsg_tracker_manager", func() error {
		return dtm.Close()
	})
	v.initLock.Lock()
	v.dmsgTracker.manager = dtm
	v.initLock.Unlock()
	v.dmsgTracker.readyOnce.Do(func() { close(v.dmsgTracker.ready) })
	return nil
}

// nolint: gocyclo
//
//gocyclo:ignore
func initDmsgpty(ctx context.Context, v *Visor, log *logging.Logger) error {
	conf := v.conf.Pty

	if conf == nil {
		log.Debug("'dmsgpty' is not configured, skipping.")
		return nil
	}

	// Unlink dmsg socket files (just in case).
	if conf.CLINet == "unix" {
		if runtime.GOOS == "windows" {
			conf.CLIAddr = pty.ParseWindowsEnv(conf.CLIAddr)
		}

		if err := osutil.UnlinkSocketFiles(v.conf.Pty.CLIAddr); err != nil {
			log.WithError(err).Errorf("Insufficient permissions to unlink socket file %q", v.conf.Pty.CLIAddr)
			return err
		}
	}

	// Use the shared peer whitelist, also used by dmsgscp and /pty, so runtime additions
	// reach all. On a phone it is pty.whitelist alone.
	wl := v.ptyWhitelist

	dmsgC := v.dmsgC
	if dmsgC == nil {
		err := errors.New("cannot create dmsgpty with nil dmsg client")
		return err
	}

	// Outbound proxy dials try skywire first and then dmsg. It is added here to keep other
	// NewHost callers unchanged.
	host := pty.NewHostWithDialer(dmsgC, wl, buildDmsgptyDialer(dmsgC, v.ensureDirectTransport))
	// Opt-in persistent pty sessions survive a dropped stream. TTL 0 means the host default,
	// and the pty AppFunc starts the sweeper.
	host.SetPersistentSessions(conf.PersistentSessions, 0)
	// An invalid entry refuses its key everything until it is fixed.
	host.SftpChildCommandSet(ptySftpChildCommand())
	host.RsyncChildCommandSet(ptyRsyncChildCommand())
	host.PeerSessionsSet(&v.peerSessions)
	if err := host.KeyAccessSet(ptyKeyAccessOf(conf.KeyAccess)); err != nil {
		log.WithError(err).Error("pty.key_access has an invalid entry; that key is refused.")
	}
	// Expose the Host so RPC can call Exec directly (DmsgPtyExec in rpc_visor.go), not via
	// the CLI socket.
	v.dmsgPty = host

	// pty runs as a launcher app (RFC #2775 Phase 3.3). RestartPolicy=Always stops `app stop
	// pty` from locking an operator out.
	ptyPort := conf.DmsgPort
	sshAddr := conf.SshListen
	launcher.RegisterApp("pty", buildPtyAppFunc(v, host, ptyPort, sshAddr))

	// dmsgscp is on by default over dmsg and skynet. Dmsgscp.Whitelist overrides the dmsgpty
	// whitelist, which is otherwise reused.
	scpConf := v.conf.Dmsgscp
	if scpConf == nil {
		scpConf = &visorconfig.Dmsgscp{} // all-defaults: enabled, port 23, default rootDir, dmsgpty whitelist
	}
	if !scpConf.Disabled {
		scpWL := wl
		if len(scpConf.Whitelist) > 0 {
			ownWL := pty.NewMemoryWhitelist()
			if err := ownWL.Add(scpConf.Whitelist...); err != nil {
				return fmt.Errorf("dmsgscp: seed whitelist: %w", err)
			}
			if err := ownWL.Add(v.conf.Hypervisors...); err != nil {
				return fmt.Errorf("dmsgscp: seed hypervisors: %w", err)
			}
			if err := ownWL.Add(v.conf.PK); err != nil {
				v.log.Errorf("Cannot add itself to the scp whitelist: %s", err)
			}
			scpWL = ownWL
		}
		// scp has one folder and one user for all, so it cannot keep a key's limits.
		scpWL = v.unlimitedOnly(scpWL)
		// Share scp's whitelist with VisorCat. It mutates in place, so runtime changes apply.
		v.dmsgWL = scpWL
		rootDir := scpConf.RootDir
		if rootDir == "" {
			rootDir = filepath.Join(v.conf.LocalPath, "scp-root")
		}
		scpHost, err := dmsgscp.NewHost(dmsgC, scpWL, rootDir)
		if err != nil {
			return fmt.Errorf("dmsgscp: build host: %w", err)
		}
		scpHost.PeerSessions = &v.peerSessions
		scpPort := scpConf.DmsgPort
		if scpPort == 0 {
			scpPort = dmsgscp.DefaultPort
		}
		serveCtx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel called in pushCloseStack
		wg := new(sync.WaitGroup)
		wg.Go(func() {
			runtimeErrors := getErrors(ctx)
			if err := scpHost.ListenAndServe(serveCtx, scpPort); err != nil {
				runtimeErrors <- fmt.Errorf("dmsgscp listen-and-serve stopped: %w", err)
			}
		})
		// Skynet mirror, which waits for the router's networker, with the same whitelist.
		goServeSkynetMirror(serveCtx, v.conf.PK, scpPort, "dmsgscp", v.log,
			func(skyLis net.Listener) {
				if err := scpHost.ServeListener(serveCtx, skyLis); err != nil {
					getErrors(ctx) <- fmt.Errorf("dmsgscp skynet mirror stopped: %w", err)
				}
			})
		v.pushCloseStack("dmsgscp.serve", func() error {
			cancel()
			wg.Wait()
			return nil
		})
		log.WithField("port", scpPort).WithField("root", rootDir).Info("dmsgscp host started (dmsg + skynet).")
	} else {
		// With scp disabled, VisorCat falls back to the dmsgpty whitelist.
		v.dmsgWL = wl
	}

	if conf.CLINet != "" {

		if conf.CLINet == "unix" {
			if err := os.MkdirAll(filepath.Dir(conf.CLIAddr), ownerRWX); err != nil {
				err := fmt.Errorf("failed to prepare unix file for dmsgpty cli listener: %w", err)
				return err
			}
		}

		cliL, err := net.Listen(conf.CLINet, conf.CLIAddr)
		if err != nil {
			err := fmt.Errorf("failed to start dmsgpty cli listener: %w", err)
			return err
		}
		// Whoever can connect gets a shell without limits, whatever the umask is.
		// In a browser tab the socket is not a file, and only the tab can connect to it.
		if conf.CLINet == "unix" && runtime.GOOS != "js" {
			if err := pathutil.FileRestrict(conf.CLIAddr); err != nil {
				cliL.Close() //nolint:errcheck,gosec
				return fmt.Errorf("failed to restrict the dmsgpty cli socket: %w", err)
			}
		}

		serveCtx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is called in pushCloseStack
		wg := new(sync.WaitGroup)

		wg.Go(func() {
			runtimeErrors := getErrors(ctx)
			if err := host.ServeCLI(serveCtx, cliL); err != nil {
				runtimeErrors <- fmt.Errorf("serve cli stopped: %w", err)
			}
		})

		v.pushCloseStack("router.serve", func() error {
			cancel()
			err := cliL.Close()
			wg.Wait()
			return err
		})
	}

	return nil
}

// dmsgOnlyDisc returns a disc client over dmsg only. It is copied from dmsgsrv to avoid
// an import cycle, and dmsgC must be able to resolve discPK.
func dmsgOnlyDisc(dmsgC *dmsg.Client, discPK cipher.PubKey, log *logging.Logger) dmsgdisc.APIClient {
	dmsgURL := fmt.Sprintf("http://%s:%d", discPK.Hex(), dmsg.DefaultDmsgHTTPPort)
	tr := dmsghttp.MakeHTTPTransport(context.Background(), dmsgC)
	return dmsgdisc.NewHTTP(dmsgURL, &http.Client{Transport: tr}, log)
}

// dmsgWSTLSCacheDirName is the folded dmsg server's autocert cache beside the config, used
// when ws_tls_cache_dir is unset.
const dmsgWSTLSCacheDirName = "dmsg-autocert"

func initDmsgServer(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.conf.Dmsg == nil || v.conf.Dmsg.Server == nil || !v.conf.Dmsg.Server.Enabled {
		return nil
	}
	srvCfg := v.conf.Dmsg.Server

	// A standalone dmsg-server config file: run the whole service in-process
	// (own key, wss, health, route-setup surfaces) — nothing below applies.
	if srvCfg.ConfigPath != "" {
		return initDmsgServerFromFile(ctx, v, log, srvCfg.ConfigPath)
	}

	dmsgC := v.dmsgC
	if dmsgC == nil {
		return nil
	}

	// Wait for dmsgC, unless this server is its only one, when the server must serve first.
	if !v.dmsgSelfOnly {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-dmsgC.Ready():
		}
	}

	// Registering over dmsg needs the discovery PK, so without it do nothing, not fail.
	discPK := dmsgboot.PKFromDmsgURL(v.conf.Dmsg.DiscoveryDmsg)
	if discPK == (cipher.PubKey{}) {
		discPK = dmsgboot.PKFromDmsgURL(v.conf.Dmsg.Discovery)
	}
	if discPK == (cipher.PubKey{}) {
		log.Warn("in-process dmsg server enabled but no dmsg discovery PK (Dmsg.DiscoveryDmsg); not starting")
		return nil
	}

	// Share the visor's transport TCP port through its cmux, unless the server has its own
	// address.
	lis := v.dmsgSharedLis
	shared := lis != nil
	localAddr := srvCfg.LocalAddress
	if !shared {
		if localAddr == "" {
			localAddr = ":8081"
		}
	}

	srvConf := dmsg.DefaultServerConfig()
	// Advertise the binary's version, or discovery shows "0.0.1" and hides who has a fix.
	srvConf.Version = dmsgsrv.EntryVersion()
	srv := dmsg.NewServer(v.conf.PK, v.conf.SK, dmsgOnlyDisc(dmsgC, discPK, log), srvConf, dmsgmetrics.NewEmpty())
	srv.SetLogger(log)
	// Services embedded under their own keys reach this server over a pipe
	// instead of a loopback socket (dmsg/server_inproc.go).
	srv.ServeInProcess()

	if !shared {
		var err error
		if lis, err = net.Listen("tcp", localAddr); err != nil {
			return fmt.Errorf("in-process dmsg server: listen on %s: %w", localAddr, err)
		}
	}
	if localAddr == "" {
		localAddr = lis.Addr().String()
	}

	go func() {
		// srv.Serve blocks until the server is closed; PublicAddress is the
		// advertised address ("" = advertise whatever the listener resolves).
		if serr := srv.Serve(lis, srvCfg.PublicAddress); serr != nil && !errors.Is(serr, dmsg.ErrClosed) {
			log.WithError(serr).Warn("in-process dmsg server stopped")
		}
	}()

	log.WithField("local_pk", v.conf.PK).
		WithField("local_address", localAddr).
		WithField("public_address", srvCfg.PublicAddress).
		WithField("shared_transport_port", shared).
		Info("Started in-process dmsg server on the visor key")

	// Serve dmsg-over-QUIC on the visor's shared QUIC socket, or every client's QUIC dial
	// fails and falls back to TCP.
	if shared && v.dmsgFactory != nil {
		udpAddr, qerr := v.dmsgFactory.SetDmsgQUICServer(srv)
		switch {
		case qerr != nil:
			log.WithError(qerr).Warn("dmsg over QUIC unavailable on the shared transport port")
		case udpAddr != nil:
			if adv := dmsgQUICAdvertisedAddr(srvCfg.PublicAddress, udpAddr); adv != "" {
				srv.AdvertiseQUIC(adv)
				log.WithField("addr_udp", adv).Info("Serving dmsg over QUIC on the shared transport port")
			}
		}
		// WebTransport with a pinned certificate hash for browsers, beside the visor's WT on the
		// same socket. Each new hash is advertised.
		_, werr := v.dmsgFactory.SetDmsgWTServer(srv, func(wtAddr net.Addr, wtHash, wtNext [32]byte) {
			adv := dmsgQUICAdvertisedAddr(srvCfg.PublicAddress, wtAddr)
			if adv == "" {
				return
			}
			wtURL := "https://" + adv + dmsg.WTPath
			srv.AdvertiseWT(wtURL, wtHash, wtNext)
			log.WithField("addr_wt", wtURL).WithField("cert_hash", hex.EncodeToString(wtHash[:])).
				Info("Serving dmsg over WebTransport on the shared transport port")
		})
		if werr != nil {
			log.WithError(werr).Warn("dmsg over WebTransport unavailable on the shared transport port")
		}
	}

	// Restore the dmsg-over-WS route, the only way browsers reach the server, which sharing
	// the transport port removed.
	if shared && v.dmsgFactory != nil {
		suffix, fromDeployment := foldedWSSSuffix(srvCfg, v.conf.PK)
		if suffix != "" {
			wssHost := v.conf.PK.DNSLabel() + "." + suffix
			wssURL := "wss://" + wssHost + "/dmsg"
			v.dmsgFactory.SetDmsgWSHandler(srv.WSHandler(wssURL))
			log.WithField("ws_url", wssURL).
				Info("Serving dmsg over WebSocket on the shared transport port")

			// Hosts without their own TLS front need one here or the wss URL refuses connections.
			// ws_tls_address turns it on, and empty keeps the external front.
			if tlsAddr := srvCfg.WSTLSAddress; tlsAddr != "" {
				cacheDir := srvCfg.WSTLSCacheDir
				if cacheDir == "" {
					cacheDir = dmsgWSTLSCacheDirName
					if p := v.conf.Path(); p != "" {
						cacheDir = filepath.Join(filepath.Dir(p), dmsgWSTLSCacheDirName)
					}
				}
				var aliases []string
				if fromDeployment {
					aliases = deployment.Prod.WSSAliasHosts(v.conf.PK.DNSLabel())
				}
				if tlsLis := dmsgsrv.ServeWSTLS(log, srv, tlsAddr, cacheDir, wssHost, wssURL, aliases...); tlsLis != nil {
					v.pushCloseStack("dmsg_server_wss", tlsLis.Close)
				}
			}
		}
	}
	v.dmsgSrv.Store(srv)
	v.dmsgSrvRole.Store(&visorapi.DmsgServerRole{
		Mode:                dmsgServerModeOwnKey,
		PK:                  v.conf.PK,
		OwnKey:              true,
		SharedTransportPort: shared,
		LocalAddress:        localAddr,
		PublicAddress:       srvCfg.PublicAddress,
		StartedAt:           time.Now(),
	})

	v.pushCloseStack("dmsg_server", func() error {
		v.dmsgSrvRole.Store(nil)
		v.dmsgSrv.Store(nil)
		cerr := srv.Close()
		// Close only a listener this server owns. The transport cmux owns the shared branch.
		if shared {
			return cerr
		}
		if lerr := lis.Close(); lerr != nil && !errors.Is(lerr, net.ErrClosed) && cerr == nil {
			cerr = lerr
		}
		return cerr
	})

	return nil
}

func initDmsgPing(ctx context.Context, v *Visor, log *logging.Logger) error {
	dmsgC := v.dmsgC
	if dmsgC == nil {
		return nil
	}

	// Wait for dmsg client to be ready
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-dmsgC.Ready():
	}

	lis, err := dmsgC.Listen(skyenv.DmsgPingPort)
	if err != nil {
		return err
	}

	v.pushCloseStack("dmsg_ping", lis.Close)

	acceptPings := func(lis net.Listener, transport string) {
		var wg sync.WaitGroup
		defer wg.Wait()
		for {
			conn, err := lis.Accept()
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
					log.WithError(err).WithField("transport", transport).
						Error("Failed to accept ping conn")
				}
				return
			}
			log.WithField("transport", transport).Debugf("Accepted ping conn from %s", conn.RemoteAddr())
			wg.Go(func() {
				handleDmsgPingConn(log, conn)
			})
		}
	}
	go acceptPings(lis, "dmsg")

	// Skynet mirror of the ping responder at the same port.
	goServeSkynetMirror(ctx, v.conf.PK, skyenv.DmsgPingPort, "dmsg_ping", log,
		func(skyLis net.Listener) {
			acceptPings(skyLis, "skynet")
		})

	log.WithField("port", skyenv.DmsgPingPort).Info("Dmsg ping listener started")
	return nil
}

func handleDmsgPingConn(log *logging.Logger, conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil {
			log.WithError(err).Debug("Error closing dmsg ping conn")
		}
	}()

	for {
		buf := make([]byte, 32*1024)
		n, err := conn.Read(buf)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.WithError(err).Error("Failed to read dmsg ping packet")
			}
			return
		}

		var size PingSizeMsg
		err = json.Unmarshal(buf[:n], &size)
		if err != nil {
			log.WithError(err).Error("Failed to unmarshal dmsg ping size")
			return
		}

		if size.Size > pingSizeMax {
			log.Warnf("Refused a ping of %d bytes", size.Size)
			return
		}

		// Ack the size message
		_, err = conn.Write([]byte("ok"))
		if err != nil {
			log.WithError(err).Error("Failed to write dmsg ping ack")
			return
		}

		// Read the full ping payload
		var ping []byte
		for len(ping) < size.Size {
			n, err = conn.Read(buf)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					log.WithError(err).Error("Failed to read dmsg ping data")
				}
				return
			}
			ping = append(ping, buf[:n]...)
		}

		// Echo back for RTT measurement
		// If EchoFull is set, echo the full payload for bandwidth testing
		if size.EchoFull {
			_, err = conn.Write(ping)
			if err != nil {
				log.WithError(err).Error("Failed to write full dmsg ping echo")
				return
			}
			log.Debugf("Echoed full dmsg ping response (%d bytes)", len(ping))
		} else {
			_, err = conn.Write([]byte("pong"))
			if err != nil {
				log.WithError(err).Error("Failed to write dmsg ping echo")
				return
			}
			log.Debug("Echoed dmsg ping response")
		}
	}
}

// initDmsgServerLatency initializes DMSG server latency tracking.
// It self-pings via each connected DMSG server on startup and hourly.
func initDmsgServerLatency(ctx context.Context, v *Visor, log *logging.Logger) error {
	dmsgC := v.dmsgC
	if dmsgC == nil {
		return nil
	}

	// Wait for dmsg client to be ready
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-dmsgC.Ready():
	}

	// Helper to measure latency to all connected servers
	measureServerLatencies := func() {
		servers := dmsgC.ConnectedServersPK()
		if len(servers) == 0 {
			log.Debug("No DMSG servers connected, skipping latency measurement")
			return
		}

		log.WithField("servers", len(servers)).Info("Measuring DMSG server latencies via self-ping")

		for _, serverPKStr := range servers {
			var serverPK cipher.PubKey
			if err := serverPK.Set(serverPKStr); err != nil {
				log.WithError(err).WithField("server", serverPKStr).Warn("Invalid server PK")
				continue
			}

			// Self-ping via this server (ping our own PK through the server)
			start := time.Now()
			conf := visorapi.PingConfig{
				PK:       v.conf.PK,
				Tries:    3,
				PcktSize: 2, // 2KB
			}

			// Use DmsgPingViaServer to ping ourselves through this specific server
			latencies, err := v.DmsgPingViaServer(conf, serverPK)
			if err != nil {
				log.WithError(err).WithField("server", serverPKStr).Warn("Failed to measure server latency")
				continue
			}

			// Calculate average latency
			var totalLatency time.Duration
			for _, lat := range latencies {
				totalLatency += lat
			}
			avgLatency := totalLatency / time.Duration(len(latencies))

			// Store the latency
			v.dmsgLatency.mu.Lock()
			v.dmsgLatency.servers[serverPK] = avgLatency
			v.dmsgLatency.mu.Unlock()

			log.WithFields(logging.Fields{
				"server":  serverPKStr,
				"latency": avgLatency.Round(time.Millisecond),
				"elapsed": time.Since(start).Round(time.Millisecond),
			}).Info("Measured DMSG server latency")
		}
	}

	// Initial measurement
	go func() {
		// Small delay to allow more servers to connect
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		measureServerLatencies()
	}()

	// Hourly measurement
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				measureServerLatencies()
			}
		}
	}()

	log.Info("DMSG server latency tracking started")
	return nil
}

// buildPtyAppFunc builds the "pty" app (RFC #2775 Phase 3.3) with dmsg, skynet and
// optional TCP listeners sharing one pty.Host across restarts.
func buildPtyAppFunc(v *Visor, host *pty.Host, dmsgPort uint16, sshAddr string) appcommon.AppFunc {
	return func(ctx context.Context, _ []string) error {
		log := v.MasterLogger().PackageLogger("app:pty")

		// Complete the IPC handshake, or the launcher times out and shows pty as stopped.
		appCl := app.NewClient(nil)
		defer appCl.Close()
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStarting)
		log.Info("Starting pty listeners.")

		wg := new(sync.WaitGroup)
		listenerCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		// Reap detached/exited persistent pty sessions for the serving
		// lifetime. No-op when PersistentSessions is off.
		go host.RunSessionGC(listenerCtx)

		// dmsg listener — primary entry. ListenAndServe blocks
		// until listenerCtx cancels or the listener fails.
		if dmsgPort != 0 {
			wg.Go(func() {
				if err := host.ListenAndServe(listenerCtx, dmsgPort); err != nil && !errors.Is(err, context.Canceled) {
					log.WithError(err).Warn("dmsg listener stopped with error")
				}
			})

			// Skynet listener so routed peers need no new dmsg stream. A nil runtimeErrors is fine.
			if closer := startSkywirePtyListener(listenerCtx, host, v.conf.PK, dmsgPort, nil); closer != nil {
				wg.Go(func() {
					<-listenerCtx.Done()
					_ = closer() //nolint:errcheck
				})
			}
			if v.services != nil {
				servePtyOverForwarding(listenerCtx, v, host, dmsgPort)
			}
		}

		// Opt-in direct TCP entry (Dmsgpty.SshListen), gated by an XK-noise handshake and the
		// shared whitelist.
		if sshAddr != "" {
			wg.Go(func() {
				if err := host.ListenAndServeTCP(listenerCtx, sshAddr, v.conf.PK, v.conf.SK); err != nil && !errors.Is(err, context.Canceled) {
					log.WithError(err).WithField("addr", sshAddr).Warn("tcp listener stopped with error")
				}
			})
			log.WithField("addr", sshAddr).Info("Mounted pty TCP entry point.")
		}

		appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)

		// Block until the app is stopped or the visor halts.
		<-ctx.Done()
		log.Info("Stopping pty listeners.")
		cancel()
		wg.Wait()
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
		return nil
	}
}

// initDmsgServerFromFile runs the standalone dmsg-server service in the visor with its
// own key and dmsg client, stopped through the close stack.
func initDmsgServerFromFile(_ context.Context, v *Visor, log *logging.Logger, path string) error {
	svc := dmsgsrv.New(&dmsgsrv.Config{ConfigPath: path}, log)
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := svc.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
			log.WithError(err).Error("in-process dmsg server (config file) stopped")
		}
	}()
	log.WithField("config_path", path).Info("Started in-process dmsg server from config file")

	role := &visorapi.DmsgServerRole{
		Mode:       dmsgServerModeConfigPath,
		ConfigPath: path,
		StartedAt:  time.Now(),
	}
	// Re-read the file for the public key and addresses, never the secret key, so `visor
	// state` can show the server's key.
	if cfg, lerr := dmsgsrv.LoadFile(path); lerr != nil {
		log.WithError(lerr).Debug("in-process dmsg server: config unreadable for state reporting")
	} else {
		role.PK = cfg.PubKey
		role.LocalAddress = cfg.LocalAddress
		role.PublicAddress = cfg.PublicAddress
	}
	v.dmsgSrvRole.Store(role)

	v.pushCloseStack("dmsg_server", func() error {
		v.dmsgSrvRole.Store(nil)
		cancel()
		<-done
		return nil
	})
	return nil
}

// foldedWSSSuffix is the domain suffix of a folded server's wss name. Its own
// suffix wins, and the deployment's applies only to a key the deployment lists, as in dmsgsrv.
func foldedWSSSuffix(srvCfg *dmsgc.DmsgServerConfig, pk cipher.PubKey) (suffix string, fromDeployment bool) {
	if s := strings.TrimPrefix(srvCfg.WSSDomainSuffix, "."); s != "" {
		return s, false
	}
	if s := strings.TrimPrefix(deployment.Prod.WSSDomainSuffix, "."); s != "" && deployment.Prod.KnownDmsgServer(pk) {
		return s, true
	}
	return "", false
}

// dmsgQUICAdvertisedAddr is the public host on the shared UDP port, or empty without a
// public host.
func dmsgQUICAdvertisedAddr(publicAddr string, udpAddr net.Addr) string {
	host, _, err := net.SplitHostPort(publicAddr)
	if err != nil || host == "" {
		return ""
	}
	ua, ok := udpAddr.(*net.UDPAddr)
	if !ok || ua.Port == 0 {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(ua.Port))
}

// ownFileServerOnly reports whether the only dmsg server conf lists is the one
// this visor runs from a config file, under that file's key.
func ownFileServerOnly(conf *dmsgc.DmsgConfig) bool {
	if conf.Server == nil || !conf.Server.Enabled || conf.Server.ConfigPath == "" {
		return false
	}
	cfg, err := dmsgsrv.LoadFile(conf.Server.ConfigPath)
	return err == nil && conf.OnlySelfServer(cfg.PubKey)
}
