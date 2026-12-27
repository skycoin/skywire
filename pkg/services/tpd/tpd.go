// Package tpd pkg/services/tpd/tpd.go c3-vis-appsvc
//
// transport-discovery as a pkg/services.Service, run by `skywire svc tpd` and `skywire svc
// run`.
package tpd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/storeconfig"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/deployment/tpd/api"
	"github.com/skycoin/skywire/pkg/deployment/tpd/cxoaggregator"
	tpdiscmetrics "github.com/skycoin/skywire/pkg/deployment/tpd/metrics"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/serverfeed"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/services"
	"github.com/skycoin/skywire/pkg/serviceuptime"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/telemetrywire"
	"github.com/skycoin/skywire/pkg/transport"
)

// Type is the registry key used in services.json blocks.
const Type = "transport-discovery"

const redisPrefix = "transport-discovery"

func init() {
	services.Register(Type, factory)
}

func factory(raw json.RawMessage, log *logging.Logger) (services.Service, error) {
	cfg, err := ParseBlock(raw)
	if err != nil {
		return nil, err
	}
	return New(cfg, log), nil
}

// New builds a Service from an already-parsed Config.
func New(cfg *Config, log *logging.Logger) services.Service {
	return &service{cfg: cfg, log: log}
}

type service struct {
	// runningAPI is the running API, whose charts the host shows on its status
	// page and whose records a neighbor reads (neighbors.go).
	runningAPI atomic.Pointer[api.API]
	// metricsPub is the running metrics feed publisher, or nil.
	metricsPub atomic.Pointer[api.MetricsCXOPublisher]
	cfg        *Config
	log        *logging.Logger

	// state, set by build and startCXO, is reported by State.
	store, nonceStore string
	cxo               services.CXOSet
	// stats, set by Run, counts the process and its traffic for the status page.
	stats *charts.ServiceStats
}

// State implements services.Stater.
func (s *service) State() services.State {
	st := services.State{Store: s.store, NonceStore: s.nonceStore}
	s.cxo.State(&st)
	return st
}

// built is everything Run and Embed share: the API and the stores
// behind it, up and running, with no listener attached yet.
type built struct {
	api    *api.API
	st     store.Store
	logger *logging.Logger
	close  func()
}

// build creates the stores and API and starts its tasks. dmsgAddr goes on /health, and
// plainHTTP is the only case that needs a durable nonce store.
func (s *service) build(ctx context.Context, logger *logging.Logger, dmsgAddr string, plainHTTP bool) (*built, error) {
	cfg := s.cfg
	var closers []func()
	closeAll := func() {
		for _, closer := range slices.Backward(closers) {
			closer()
		}
	}

	storeCfg := cfg.StoreConfig()

	// Open the uptime recorder first, so a panic in redis or dmsg startup still leaves a session
	// row. Failure only loses /uptime/*.
	var uptimeRec *serviceuptime.Recorder
	if cfg.UptimeDB != "" {
		rec, rErr := serviceuptime.New(cfg.UptimeDB, serviceuptime.Config{
			Service: "transport-discovery",
			Version: buildinfo.Version(),
			Commit:  buildinfo.Commit(),
		})
		if rErr != nil {
			logger.WithError(rErr).Warn("Service-self uptime recorder unavailable")
		} else {
			uptimeRec = rec
			closers = append(closers, func() { _ = uptimeRec.Close() }) //nolint:errcheck
			uptimeRec.Start()
		}
	}

	for _, k := range cfg.Whitelist {
		k = strings.TrimSpace(k)
		if k != "" {
			api.WhitelistPKs.Set(k)
		}
	}

	s.store = services.StoreKind(storeCfg.Type)
	st, err := store.New(ctx, storeCfg, cfg.EntryTimeout.Std(), logger)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("transport-discovery: create store: %w", err)
	}
	closers = append(closers, st.Close)
	// TPD writes every transport, so it serves whole-set reads from memory, also for a route
	// finder in this process (store.SharedLiveStore).
	live := false
	if ls, ok := st.(interface {
		EnableLiveSet(ctx context.Context, url string) error
	}); ok {
		live = true
		if err := ls.EnableLiveSet(ctx, storeCfg.URL); err != nil {
			closeAll()
			return nil, fmt.Errorf("transport-discovery: load live transport set: %w", err)
		}
	} else {
		// An in-memory store is the whole set already.
		store.ShareStore(ctx, storeCfg.URL, st)
	}

	nonceStoreConfig := cfg.NonceStoreConfig(plainHTTP)
	s.nonceStore = services.StoreKind(nonceStoreConfig.Type)
	nonceStore, err := httpauth.NewNonceStore(ctx, nonceStoreConfig, redisPrefix)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("transport-discovery: init nonce store: %w", err)
	}

	metricsutil.ServeHTTPMetrics(ctx, logger, cfg.MetricsAddr)

	var m tpdiscmetrics.Metrics
	if cfg.MetricsAddr == "" {
		m = tpdiscmetrics.NewEmpty()
	} else {
		m = tpdiscmetrics.NewVictoriaMetrics()
	}

	enableMetrics := cfg.MetricsAddr != ""
	storeDataPath := cfg.StoreDataPath
	if storeDataPath == "" {
		storeDataPath = "/var/lib/skywire/tpd/bandwidth"
	}
	if la, ok := st.(interface{ SetLeafArchive(string) }); ok {
		la.SetLeafArchive(filepath.Join(storeDataPath, "leaves"))
	}
	if ua, ok := st.(interface{ SetUptimeArchive(string) }); ok {
		ua.SetUptimeArchive(filepath.Join(storeDataPath, "tp-uptime"))
	}
	tpdAPI := api.New(logger, st, nonceStore, enableMetrics, m, dmsgAddr, storeDataPath)
	s.runningAPI.Store(tpdAPI)
	tpdAPI.SetEntryTimeout(cfg.EntryTimeout.Std())
	if live {
		if err := tpdAPI.SeedReconcile(ctx); err != nil {
			logger.WithError(err).Warn("could not seed the reconcile from the live set; the first reports re-register")
		}
	}
	if uptimeRec != nil {
		tpdAPI.SetUptimeRecorder(uptimeRec)
	}
	logger.Infof("Transport entry timeout: %v", cfg.EntryTimeout)

	go tpdAPI.RunBackgroundTasks(ctx, logger)
	if cs, err := s.chartStore(ctx, storeCfg); err != nil {
		logger.WithError(err).Warn("charts unavailable")
	} else {
		tpdAPI.Stats = s.stats
		tpdAPI.StartCharts(ctx, cs, logger)
	}

	return &built{api: tpdAPI, st: st, logger: logger, close: closeAll}, nil
}

// Embed runs transport-discovery in a host, which mounts the returned API on its dmsg HTTP
// port. CXO runs on the host's client and key, and nothing listens.
func (s *service) Embed(ctx context.Context, host services.Host) (http.Handler, error) {
	logger := host.Log
	if logger == nil {
		logger = services.NewLogger(s.cfg.LogTag("transport_discovery"), s.cfg.LogLevel)
	}
	b, err := s.build(ctx, logger, host.DmsgAddr, false)
	if err != nil {
		return nil, err
	}
	go func() {
		<-ctx.Done()
		b.close()
	}()
	if host.DmsgClient != nil {
		s.startCXO(ctx, host.DmsgClient, host.CXO, b.st, b.api, host.SK, logger)
	}
	return b.api, nil
}

// Run is the long-lived loop with redis, the API, svcmode and optional CXO aggregator and
// publishers, configured from Config.
func (s *service) Run(ctx context.Context) error {
	cfg := s.cfg

	logger := services.NewLogger(cfg.LogTag("transport_discovery"), cfg.LogLevel)
	s.stats = charts.NewServiceStats("transport discovery")
	s.cxo.Stats = s.stats
	defer cfg.StartPprof(logger)()

	id := cfg.Identity(logger)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	b, err := s.build(runCtx, logger, id.DmsgAddr, true)
	if err != nil {
		return err
	}
	defer b.close()
	tpdAPI := b.api

	h, err := cfg.Listen(runCtx, id, services.Listener{
		Name:        "transport-discovery",
		DefaultAddr: ":9091",
		Handler:     tpdAPI,
		Dmsg:        cfg.Dmsg,
		Stats:       s.stats,
		OnDmsgServersUpdated: func(s []string) {
			tpdAPI.DmsgServers.Store(s)
		},
	}, logger)
	if err != nil {
		return err
	}
	defer h.Close()

	services.ServeCharts(runCtx, cfg.ChartsAddr, tpdAPI.ChartsPage, logger, tpdAPI.ChartsExtra()...)

	if h.DmsgClient != nil {
		dmsgDiscDmsg := services.DmsgDiscovery(cfg.Dmsg)
		s.startCXO(runCtx, h.DmsgClient, nil, b.st, tpdAPI, id.SK, logger)
		tpdAPI.SetDmsgDiscovery(&http.Client{Transport: dmsghttp.MakeHTTPTransport(runCtx, h.DmsgClient)}, dmsgDiscDmsg)
		if mgr := dmsgdFeed(h.DmsgClient, dmsgDiscDmsg, logger); mgr != nil {
			tpdAPI.SetDmsgDiscoveryFeed(mgr)
			defer mgr.Close()
		}
		arDmsg := cfg.AddressResolverDmsg
		if arDmsg == "" {
			arDmsg = dmsg.Prod.AddressResolver
		}
		if mgr := arBindingsFeed(h.DmsgClient, arDmsg, logger); mgr != nil {
			tpdAPI.SetARBindingsFeed(mgr)
			defer mgr.Close()
		}
	}

	return services.Wait(runCtx, h, logger)
}

// startCXO starts TPD's CXO aggregators and publishers on dmsgC under sk. A host lends its
// nodes and feeds its own feed in-process. Each piece is best effort.
func (s *service) startCXO(
	ctx context.Context,
	dmsgC *dmsg.Client,
	host services.CXOHost,
	st store.Store,
	tpdAPI *api.API,
	sk cipher.SecKey,
	logger *logging.Logger,
) {
	sink := &aggregatorSink{Store: st, api: tpdAPI}
	s.cxo.StartAggregator(ctx, host, logger, "telemetry", skyenv.DmsgCXOPort, func(n *node.Node) (services.Aggregator, error) {
		return cxoaggregator.New(dmsgC, sk, sink, cxoaggregator.Config{
			Node:                n,
			Logger:              logging.MustGetLogger("tpd-cxo-aggregator"),
			TelemetryApplyEvery: time.Duration(s.cfg.TelemetryApplyEvery),
		})
	})
	// The visors' opt-in tp-list feed holds only the transport list, so it fills in about one
	// round trip. Visors with only the combined feed never dial this port.
	s.cxo.StartAggregator(ctx, host, logger, "tp-list", skyenv.DmsgVisorTPListCXOPort, func(n *node.Node) (services.Aggregator, error) {
		return cxoaggregator.New(dmsgC, sk, sink, cxoaggregator.Config{
			DmsgPort: skyenv.DmsgVisorTPListCXOPort,
			Node:     n,
			Logger:   logging.MustGetLogger("tpd-cxo-tplist-aggregator"),
		})
	})

	mp, err := api.StartMetricsCXOPublisher(ctx, tpdAPI, dmsgC, sk, logger)
	if mp != nil {
		s.metricsPub.Store(mp)
	}
	s.cxo.AddPublisher(ctx, logger, "metrics", skyenv.DmsgTPDMetricsCXOPort, mp, err)
	up, err := api.StartUptimeCXOPublisher(ctx, tpdAPI, dmsgC, sk, logger)
	s.cxo.AddPublisher(ctx, logger, "uptime", skyenv.DmsgTPDUptimeCXOPort, up, err)
	rp, err := api.StartRoutingCXOPublisher(ctx, tpdAPI, dmsgC, sk, api.RoutingFeedConfig{
		Every:         time.Duration(s.cfg.RoutingPublishEvery),
		SnapshotEvery: s.cfg.RoutingSnapshotEvery,
		Smoothing:     api.RoutingSmoothing{LatencyWindow: s.cfg.RoutingLatencyWindow, Hysteresis: s.cfg.RoutingHysteresis},
	}, logger)
	s.cxo.AddPublisher(ctx, logger, "routing", skyenv.DmsgTPDRoutingCXOPort, rp, err)
	sp, err := api.StartStatsCXOPublisher(ctx, tpdAPI, dmsgC, sk, logger)
	s.cxo.AddPublisher(ctx, logger, "stats", skyenv.DmsgTPDStatsCXOPort, sp, err)
	kp, err := api.StartPerKeyCXOPublisher(ctx, tpdAPI, dmsgC, sk, logger)
	s.cxo.AddPublisher(ctx, logger, "perkey", skyenv.DmsgTPDPerKeyCXOPort, kp, err)
	vp, err := api.StartVisorBWCXOPublisher(ctx, tpdAPI, dmsgC, sk, logger)
	s.cxo.AddPublisher(ctx, logger, "visorbw", skyenv.DmsgTPDVisorBWCXOPort, vp, err)
}

// aggregatorSink composes cxoaggregator.Sink, with telemetry from store.Store and metadata
// from the API, which also needs mirrorEdges.
type aggregatorSink struct {
	store.Store
	api *api.API
}

// ApplyTelemetry forwards a telemetry batch to the store (store.TelemetryBatchStore),
// which the embedded store.Store interface does not expose.
func (s *aggregatorSink) ApplyTelemetry(ctx context.Context, updates []store.TelemetryUpdate) error {
	return s.Store.(store.TelemetryBatchStore).ApplyTelemetry(ctx, updates)
}

// TransportEdges returns the edges the store knows of the given transports.
func (s *aggregatorSink) TransportEdges(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][2]cipher.PubKey, error) {
	src, ok := s.Store.(interface {
		TransportEdges(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][2]cipher.PubKey, error)
	})
	if !ok {
		return nil, nil
	}
	return src.TransportEdges(ctx, ids)
}

// RecordTransportHeartbeats forwards a heartbeat batch to the store
// (store.BatchStore).
func (s *aggregatorSink) RecordTransportHeartbeats(ctx context.Context, entries []*transport.Entry, at time.Time) error {
	return s.Store.(store.BatchStore).RecordTransportHeartbeats(ctx, entries, at)
}

func (s *aggregatorSink) RegisterTransportFromCXO(ctx context.Context, entry *transport.Entry, reporter cipher.PubKey, version string) error {
	return s.api.RegisterTransportFromCXO(ctx, entry, reporter, version)
}

func (s *aggregatorSink) ReconcileTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error {
	return s.api.ReconcileTransportsFromCXO(ctx, entries, reporter, version)
}

// RefreshTransportsFromCXO implements cxoaggregator.Sink.
func (s *aggregatorSink) RefreshTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error {
	return s.api.RefreshTransportsFromCXO(ctx, entries, reporter, version)
}

func (s *aggregatorSink) DeregisterTransportFromCXO(ctx context.Context, id uuid.UUID, reporter cipher.PubKey) error {
	return s.api.DeregisterTransportFromCXO(ctx, id, reporter)
}

// Defaults applied when Config fields are zero, exposed so the cmd package uses the same
// flag defaults.
var (
	DefaultEntryTimeout  = 5 * time.Minute
	DefaultStoreDataPath = "/var/lib/skywire/tpd/bandwidth"
	DefaultUptimeDB      = "/var/lib/skywire/tpd/uptime.db"
	DefaultRedisPoolSize = 10
	_                    = dmsgboot.DmsgConfig{} // keep cmdutil import in this file when refactored
)

// AggregatorPorts implements services.CXOAggregating.
func (s *service) AggregatorPorts() []uint16 {
	return []uint16{skyenv.DmsgCXOPort, skyenv.DmsgVisorTPListCXOPort}
}

// chartStore keeps the chart samples next to the transports.
func (s *service) chartStore(ctx context.Context, sc storeconfig.Config) (charts.Store, error) {
	if sc.Type != storeconfig.Redis {
		return charts.NewMemoryStore(), nil
	}
	return charts.NewRedisStore(ctx, sc.URL, sc.Password, redisPrefix)
}

// dmsgdFeed holds dmsg discovery's clients-by-server feed for the marking of
// dmsg server visors, or returns nil when dmsg discovery has no dmsg key.
func dmsgdFeed(dmsgC *dmsg.Client, discURL string, log *logging.Logger) *cxosub.Manager {
	pk := dmsgboot.PKFromDmsgURL(discURL)
	if pk.Null() {
		return nil
	}
	mgr := cxosub.NewManager(cxosub.Deps{
		Dmsg: func() *dmsg.Client { return dmsgC },
		FeedSpec: func(f cxosub.Feed) (cipher.PubKey, uint16, string, error) {
			if f != cxosub.FeedDMSGDClientsByServer {
				return cipher.PubKey{}, 0, "", fmt.Errorf("feed %s is not held here", cxosub.FeedString(f))
			}
			return pk, skyenv.DmsgDMSGDClientsByServerCXOPort, serverfeed.Prefix, nil
		},
		Log: log,
	}, 0)
	mgr.Pin(cxosub.FeedDMSGDClientsByServer)
	return mgr
}

// arBindingsFeed subscribes to the address resolver's bindings feed at arURL,
// or returns nil when arURL names no dmsg peer.
func arBindingsFeed(dmsgC *dmsg.Client, arURL string, log *logging.Logger) *cxosub.Manager {
	pk := dmsgboot.PKFromDmsgURL(arURL)
	if pk.Null() {
		return nil
	}
	mgr := cxosub.NewManager(cxosub.Deps{
		Dmsg: func() *dmsg.Client { return dmsgC },
		FeedSpec: func(f cxosub.Feed) (cipher.PubKey, uint16, string, error) {
			if f != cxosub.FeedARBindings {
				return cipher.PubKey{}, 0, "", fmt.Errorf("feed %s is not held here", cxosub.FeedString(f))
			}
			return pk, skyenv.DmsgARBindingsCXOPort, "", nil
		},
		Log: log,
	}, 0)
	mgr.Pin(cxosub.FeedARBindings)
	return mgr
}

// ChartsPage is the charts page of the running service, for the host's status
// page. Nil before the service has started.
func (s *service) ChartsPage() *charts.Page {
	if a := s.runningAPI.Load(); a != nil {
		return a.Charts()
	}
	return nil
}

// ApplyCheckpoints passes stream checkpoints to a store that matches them.
func (s *aggregatorSink) ApplyCheckpoints(ctx context.Context, id uuid.UUID, reporter cipher.PubKey, sent, recv telemetrywire.DirCheckpoints) error {
	if c, ok := s.Store.(cxoaggregator.CheckpointSink); ok {
		return c.ApplyCheckpoints(ctx, id, reporter, sent, recv)
	}
	return nil
}
