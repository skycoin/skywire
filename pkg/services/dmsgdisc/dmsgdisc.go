// Package dmsgdisc pkg/services/dmsgdisc/dmsgdisc.go c3-vis-appsvc
//
// dmsg-discovery as a pkg/services.Service. Servers register over plain HTTP, so --mode=dmsg
// is rejected, while visors may query over HTTP or dmsg.
package dmsgdisc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/api"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/regcxo"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/services"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/svcmode"
	"github.com/skycoin/skywire/pkg/tcpproxy"
)

// Type is the registry key used in services.json blocks.
const Type = "dmsg-discovery"

// RedisPasswordEnvName is the env var holding the redis password, exported so help text and
// docs can use it.
const RedisPasswordEnvName = "REDIS_PASSWORD"

func init() {
	services.Register(Type, factory)
}

// factory parses a services.json block into a Config and returns a
// Service. The supervisor calls this once per dmsg-discovery block.
func factory(raw json.RawMessage, log *logging.Logger) (services.Service, error) {
	cfg, err := ParseBlock(raw)
	if err != nil {
		return nil, err
	}
	return New(cfg, log), nil
}

// New builds a Service from a parsed Config, for both the cobra command and the factory.
func New(cfg *Config, log *logging.Logger) services.Service {
	return &service{cfg: cfg, log: log}
}

// service is the runnable instance. Lowercase: callers go through
// New / factory so we can change the internal layout freely.
type service struct {
	// chartsAPI is the running API, whose charts the host shows on its status page.
	chartsAPI atomic.Pointer[api.API]
	cfg       *Config
	log       *logging.Logger
	// stats, set by Run, counts the process and its traffic for the status page.
	stats *charts.ServiceStats
}

// Run is the long-lived loop. It returns when ctx is canceled or startup fails, and rejects
// pure dmsg mode.
func (s *service) Run(ctx context.Context) error {
	cfg := s.cfg
	log := services.NewLogger(cfg.LogTag("dmsg_disc"), cfg.LogLevel)
	s.stats = charts.NewServiceStats("dmsg discovery")

	pk, sk := cfg.PubKey, cfg.SecKey
	if pk.Null() && !sk.Null() {
		var err error
		if pk, err = sk.PubKey(); err != nil {
			log.WithError(err).Warn("dmsg-discovery: derive public key from secret key failed; skipping dmsg surfaces")
		}
	}

	defer cfg.StartPprof(log)()

	metricsutil.ServeHTTPMetrics(ctx, log, cfg.MetricsAddr)

	db, err := openStore(ctx, cfg, log)
	if err != nil {
		return fmt.Errorf("dmsg-discovery: open store: %w", err)
	}

	var m metrics.Metrics
	if cfg.MetricsAddr == "" {
		m = metrics.NewEmpty()
	} else {
		m = metrics.NewVictoriaMetrics()
	}

	var dmsgAddr string
	if !pk.Null() {
		dmsgPort := cfg.DmsgPort
		if dmsgPort == 0 {
			dmsgPort = dmsg.DefaultDmsgHTTPPort
		}
		dmsgAddr = fmt.Sprintf("%s:%d", pk.Hex(), dmsgPort)
	}
	enableMetrics := cfg.MetricsAddr != ""
	entryTimeout := cfg.EntryTimeout.Std()
	a := api.New(log, db, m, cfg.Testing, cfg.EnableLoadTesting, enableMetrics, dmsgAddr, cfg.AuthPassphrase, entryTimeout)
	s.chartsAPI.Store(a)

	for _, k := range cfg.Whitelist {
		api.WhitelistPKs.Set(k)
	}

	a.OfficialServers = officialServersMap(officialServerPKs(cfg.OfficialServers))

	// dmsg servers register here over plain HTTP before dmsg exists, so this
	// service keeps its HTTP listener by default.
	mode := cfg.Mode
	if mode == "" && !sk.Null() {
		mode = string(svcmode.ModeDual)
	}
	resolvedMode, err := svcmode.ResolveMode(mode, !sk.Null())
	if err != nil {
		return fmt.Errorf("dmsg-discovery: invalid mode %q: %w", cfg.Mode, err)
	}
	if resolvedMode == svcmode.ModeDmsg {
		return errors.New("dmsg-discovery: cannot run in mode=dmsg — dmsg-servers must reach this service over plain HTTP to register; use mode=http or mode=dual")
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go a.RunBackgroundTasks(runCtx, log)
	a.Stats = s.stats
	a.StartCharts(runCtx, chartStore(runCtx, cfg, log), log)
	if cfg.ChartsAddr != "" {
		log.WithField("addr", cfg.ChartsAddr).Info("Serving the charts page...")
		go func() {
			if err := charts.Serve(runCtx, cfg.ChartsAddr, http.HandlerFunc(a.ChartsPage)); err != nil {
				log.WithError(err).Error("charts listener failed")
			}
		}()
	}

	addr := cfg.Addr
	if addr == "" {
		addr = ":9090"
	}
	log.WithField("addr", addr).Info("Serving discovery API...")
	served := make(chan struct{})
	defer func() { cancel(); <-served }() // a restart needs the port
	go func() {
		defer close(served)
		if listenErr := listenAndServe(runCtx, addr, s.stats.Handler(a)); listenErr != nil {
			log.Errorf("ListenAndServe: %v", listenErr)
			cancel()
		}
	}()

	if !pk.Null() && resolvedMode.IncludesDmsg() {
		if err := s.runDMSG(runCtx, cancel, cfg, a, pk, sk, log); err != nil {
			return err
		}
	}

	<-runCtx.Done()
	return nil
}

// serverHealthFetchTimeout bounds one server's /health read for the status page.
const serverHealthFetchTimeout = 15 * time.Second

func (s *service) runDMSG(
	ctx context.Context,
	cancel context.CancelFunc,
	cfg *Config,
	a *api.API,
	pk cipher.PubKey,
	sk cipher.SecKey,
	log *logging.Logger,
) error {
	// The transit set comes from config.dmsg_servers, else the embedded keyring, else polling the
	// API, which blocks until a server registers over HTTP.
	var servers []*disc.Entry
	switch {
	case len(cfg.DmsgServers) > 0:
		servers = cfg.DmsgServers
		log.WithField("count", len(servers)).WithField("source", "config").
			Info("preloading dmsg-servers from config")
	default:
		src := deployment.Prod
		srcName := "deployment.Prod"
		servers = src.ToDiscEntries()
		if len(servers) > 0 {
			log.WithField("count", len(servers)).WithField("source", srcName).
				Info("preloading dmsg-servers from embedded deployment keyring")
		} else {
			log.Warn("no dmsg-servers in embedded deployment keyring; falling back to API self-poll (legacy behavior; blocks until at least one server registers over HTTP)")
			servers = pollServersUntilFound(ctx, a, cfg.DmsgServerType, log)
		}
	}

	dmsgCfg := &dmsg.Config{
		MinSessions:          0,
		UpdateInterval:       dmsg.DefaultUpdateInterval,
		ConnectedServersType: cfg.DmsgServerType,
	}
	keys := cipher.PubKeys{pk}
	dClient := direct.NewClient(direct.GetAllEntries(keys, servers), log)

	dmsgDC, closeDmsgDC, err := direct.StartDmsg(ctx, log, pk, sk, dClient, dmsgCfg)
	if err != nil {
		return fmt.Errorf("dmsg-discovery: start direct dmsg client: %w", err)
	}
	go func() {
		<-ctx.Done()
		closeDmsgDC()
	}()

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.DmsgServers.Store(dmsgDC.ConnectedServersPK())
			}
		}
	}()

	// Dial the configured servers at once so each gets a path to register. updateServers reads
	// redis, which is empty at cold start.
	go connectConfiguredServers(ctx, servers, a, dClient, dmsgDC, cfg.DmsgServerType, log)

	wl := cfg.SurveyKeys()
	// Fold pprof + /debug/log onto the main dmsg :80 (survey-gated) instead of a
	// separate :81 listener. The ring buffer captures recent global-logger output.
	rb := logging.RingBufferHooked(ctx, cfg.LogHookLevel)
	s.stats.CountDmsg(dmsgDC)
	a.SetServerHealthClient(&http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgDC), Timeout: serverHealthFetchTimeout})
	s.stats.NamePort(dmsg.DefaultDmsgHTTPPort, "http")
	s.stats.NamePort(skyenv.DmsgDMSGDClientsByServerCXOPort, "cxo clients-by-server")
	handler := dmsghttp.WithDebug(s.stats.Handler(a), wl, rb.Bytes)
	go func() {
		if dmsgErr := dmsghttp.ListenAndServe(ctx, sk, handler, dClient, dmsg.DefaultDmsgHTTPPort, dmsgDC, log); dmsgErr != nil {
			log.Errorf("dmsghttp.ListenAndServe: %v", dmsgErr)
			cancel()
		}
	}()

	pub, perr := api.StartClientsByServerCXOPublisher(dmsgDC, sk, log)
	if perr != nil {
		log.WithError(perr).Error("Failed to start CXO clients-by-server publisher, continuing without it")
	} else {
		a.SetClientsByServerCXOPublisher(pub)
		// Pre-warm the publisher from redis, or a subscriber after a restart gets an empty Root and
		// times out.
		a.WarmCXOFromStore(ctx, log)
		go a.RunServersCXO(ctx, log)
		go func() {
			<-ctx.Done()
			pub.Close() //nolint:errcheck,gosec
		}()
	}

	// CXO registration lets visors publish signed entries instead of re-PUTting them. It is inert
	// until they subscribe, and HTTP registration works if it fails.
	services.ConsumeSystemFeed(ctx, log, pk, regcxo.NewFeedConsumer(a, log))
	if dmsgDC != nil {
		agg, aerr := regcxo.New(dmsgDC, sk, a, regcxo.Config{Logger: log})
		if aerr != nil {
			log.WithError(aerr).Error("Failed to start registration-over-CXO aggregator, continuing without it")
		} else {
			agg.Run(ctx)
			go func() {
				<-ctx.Done()
				agg.Close() //nolint:errcheck,gosec
			}()
			log.WithField("feed_pk", agg.FeedPK()).
				WithField("port", skyenv.DmsgDMSGDRegistrationCXOPort).
				Info("Registration-over-CXO aggregator running")
		}
	}

	return nil
}

func openStore(ctx context.Context, cfg *Config, log *logging.Logger) (store.Storer, error) {
	// Testing with no redis URL uses an in-memory store, as services.Common.StoreType does.
	// Production and docker e2e set redis explicitly.
	if cfg.Testing && cfg.Redis == "" {
		log.Info("testing with no redis URL: using in-memory dmsg-discovery store")
		return store.NewStore(ctx, "mock", &store.Config{}, log)
	}
	dbConf := &store.Config{
		URL:      cfg.Redis,
		Password: os.Getenv(RedisPasswordEnvName),
		Timeout:  cfg.EntryTimeout.Std(),
		PoolSize: cfg.PoolSize(),
	}
	if dbConf.URL == "" {
		dbConf.URL = store.DefaultURL
	}
	return store.NewStore(ctx, "redis", dbConf, log)
}

// officialServerPKs returns the configured allowlist, else the deployment seed list. A list
// kept by hand drifts from the seed list and marks real servers "community".
func officialServerPKs(configured []string) []string {
	if len(configured) > 0 {
		return configured
	}
	pks := make([]string, 0, len(dmsg.Prod.DmsgServers))
	for i := range dmsg.Prod.DmsgServers {
		if dmsg.Prod.DmsgServers[i].Static.Null() {
			continue
		}
		pks = append(pks, dmsg.Prod.DmsgServers[i].Static.Hex())
	}
	return pks
}

func officialServersMap(list []string) map[string]bool {
	if len(list) == 0 {
		return map[string]bool{}
	}
	m := make(map[string]bool, len(list))
	for _, k := range list {
		k = strings.TrimSpace(k)
		if k != "" {
			m[k] = true
		}
	}
	return m
}

// pollServersUntilFound is the last-resort bootstrap for an empty embedded keyring. It polls
// each minute until servers appear, or returns empty when ctx is canceled.
func pollServersUntilFound(ctx context.Context, a *api.API, dmsgServerType string, log logging.FieldLogger) []*disc.Entry {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		servers, err := a.AllServers(ctx, log)
		if err != nil {
			log.WithError(err).Error("error getting dmsg-servers")
		}
		if dmsgServerType != "" {
			servers = filterServersByType(servers, dmsgServerType)
		}
		if len(servers) > 0 {
			return servers
		}
		log.Warn("no dmsg-servers found, retrying in 1 minute")
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// connectConfiguredServers keeps sessions to configured servers, not the empty redis set.
// This breaks the cold-start cycle where servers need a session to register.
func connectConfiguredServers(ctx context.Context, servers []*disc.Entry, a *api.API, dClient disc.APIClient, dmsgC *dmsg.Client, dmsgServerType string, log logging.FieldLogger) {
	const minInterval, maxInterval = time.Second, 30 * time.Second
	interval := minInterval
	for {
		// Dial every configured and registered server, since a relay through one disc is not on gives
		// dmsg error 202. The registered address wins, and static ones cover a cold start.
		set := reconcileServerSet(ctx, servers, a, dmsgServerType, log)
		connected := 0
		for _, server := range set {
			dClient.PostEntry(ctx, server) //nolint:errcheck,gosec
			if err := dmsgC.EnsureSession(ctx, server); err != nil {
				log.WithField("remote_pk", server.Static).WithError(err).
					Debug("dmsg-disc: dialing dmsg-server")
				continue
			}
			connected++
		}
		if connected == len(set) {
			interval = maxInterval // fully connected: drop to maintenance cadence
		} else {
			log.WithField("connected", connected).WithField("total", len(set)).
				Info("dmsg-disc: maintaining dmsg-server sessions")
			if interval < maxInterval {
				if interval *= 2; interval > maxInterval {
					interval = maxInterval
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// reconcileServerSet merges seed servers with AllServers, the registered entry winning. A
// fetch error falls back to the seed set for that tick.
func reconcileServerSet(ctx context.Context, static []*disc.Entry, a *api.API, dmsgServerType string, log logging.FieldLogger) []*disc.Entry {
	reg, err := a.AllServers(ctx, log)
	if err != nil {
		log.WithError(err).Debug("dmsg-disc: registry fetch failed; using static seed set this tick")
		reg = nil
	} else if dmsgServerType != "" {
		reg = filterServersByType(reg, dmsgServerType)
	}
	return mergeServersByPK(static, reg)
}

// mergeServersByPK unions static and registered servers by PK, the registered entry winning.
// It is pure.
func mergeServersByPK(static, registered []*disc.Entry) []*disc.Entry {
	byPK := make(map[cipher.PubKey]*disc.Entry, len(static)+len(registered))
	for _, s := range static {
		if s != nil {
			byPK[s.Static] = s
		}
	}
	for _, s := range registered {
		if s != nil && s.Server != nil {
			byPK[s.Static] = s // registered (current) address wins over static config
		}
	}
	out := make([]*disc.Entry, 0, len(byPK))
	for _, s := range byPK {
		out = append(out, s)
	}
	return out
}

func filterServersByType(in []*disc.Entry, dmsgServerType string) []*disc.Entry {
	out := make([]*disc.Entry, 0, len(in))
	for _, s := range in {
		if s.Server != nil && s.Server.ServerType == dmsgServerType {
			out = append(out, s)
		}
	}
	return out
}

func listenAndServe(ctx context.Context, addr string, handler http.Handler) error {
	return tcpproxy.Serve(ctx, &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 3 * time.Second,
	})
}

// chartStore keeps the chart samples in the discovery's redis, or in memory
// where the discovery itself runs without one.
func chartStore(ctx context.Context, cfg *Config, log *logging.Logger) charts.Store {
	if cfg.Testing && cfg.Redis == "" {
		return charts.NewMemoryStore()
	}
	url := cfg.Redis
	if url == "" {
		url = store.DefaultURL
	}
	st, err := charts.NewRedisStore(ctx, url, os.Getenv(RedisPasswordEnvName), "dmsg-discovery")
	if err != nil {
		log.WithError(err).Warn("charts: redis unavailable, keeping samples in memory")
		return charts.NewMemoryStore()
	}
	return st
}

// ChartsPage is the charts page of the running service, for the host's status
// page. Nil before the service has started.
func (s *service) ChartsPage() *charts.Page {
	if a := s.chartsAPI.Load(); a != nil {
		return a.Charts()
	}
	return nil
}
