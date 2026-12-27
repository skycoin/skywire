// Package api pkg/deployment/tpd/api/api.go c3-net-discovery
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/deployment/netgraph"
	tpdiscmetrics "github.com/skycoin/skywire/pkg/deployment/tpd/metrics"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/serviceuptime"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	transportsCacheDelay = 30 * time.Second
	uptimesCacheDelay    = 5 * time.Minute
	backupTickerDelay    = 1 * time.Hour
)

var (
	// ErrEmptyPubKey indicates that provided public key is empty.
	ErrEmptyPubKey = errors.New("public key cannot be empty")
	// ErrInvalidPubKey indicates that provided public key is invalid.
	ErrInvalidPubKey = errors.New("public key is invalid")
	// ErrEmptyTransportID indicates that provided transport ID is empty.
	ErrEmptyTransportID = errors.New("transport ID cannot be empty")
	// ErrInvalidTransportID indicates that provided transport ID is invalid.
	ErrInvalidTransportID = errors.New("transport ID is invalid")
	// ErrBadInput occurs in case of bad input
	ErrBadInput = errors.New("error bad input")
	// WhitelistPKs holds the keys allowed to call the bulk deregistration endpoint.
	WhitelistPKs = httpauth.NewWhitelist()
)

// API register all the API endpoints.
// It implements a net/http.Handler.
type API struct {
	// versions caches the key to version map behind versionOf.
	versions struct {
		mu sync.Mutex
		at time.Time
		m  map[cipher.PubKey]string
	}

	// Stats, when set, adds the process and traffic charts to the status page.
	Stats *charts.ServiceStats

	http.Handler
	metrics                     tpdiscmetrics.Metrics
	reqsInFlightCountMiddleware *metricsutil.RequestsInFlightCountMiddleware
	rateLimiter                 *PubKeyRateLimiter
	store                       store.Store
	reconcile                   *reconcileThrottle
	startedAt                   time.Time
	dmsgAddr                    string
	DmsgServers                 httputil.DmsgServerList
	backupPath                  string

	// charts is set once StartCharts runs; until then / answers 404.
	chartState atomic.Pointer[tpdCharts]
	// dmsgRoles is set when TPD can reach dmsg discovery over dmsg.
	dmsgRoles atomic.Pointer[dmsgRoles]
	// arIPs holds visors' public IPs from the address resolver's feed.
	arIPs arIPs

	transportsCache         []*transport.Entry
	transportsCacheFiltered []*transport.Entry // excludes self-transports
	// transportsCacheAt identifies the snapshot of the two slices above. Read endpoints publish
	// it (see snapshotHeaders) so a consumer can tell if two bodies share a snapshot.
	transportsCacheAt time.Time
	transportsMu      sync.RWMutex

	// edgeRespCache memoizes the marshaled and gzipped /transports/edge:<PK> body per edge, so
	// repeated polls cost one redis round trip.
	edgeRespCache *edgeRespCache

	// wholeNetwork admits one request at a time that reads every visor or transport.
	wholeNetwork chan struct{}

	uptimesCache   []store.VisorSummary
	uptimesV2Cache []store.VisorSummary
	uptimesMu      sync.RWMutex

	// Service-self uptime recorder (nil until SetUptimeRecorder).
	// Surfaces /uptime/* routes; 503s until wired.
	uptimeRecorder *serviceuptime.Recorder
	uptimeMu       sync.RWMutex

	// dhtMirror mirrors the full transport list of each edge PK to the DHT, matching
	// GET /transports/edge:{pk}. Delete runs when an edge has no transports left.
	dhtMirror interface {
		Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
		MirrorMany(subjectPKs []cipher.PubKey, entry any, seq uint64)
		Delete(subjectPK cipher.PubKey)
	}
}

// HealthCheckResponse is the /health body every service shares.
type HealthCheckResponse = httputil.HealthCheckResponse

// maxBodyBytes caps a request body. The largest is a transport registration,
// 1653 transports from the busiest visor (2026-10-05) at ~805 bytes each, 1.3 MiB.
const maxBodyBytes = 8 << 20

// New constructs a new API instance.
func New(log logging.FieldLogger, s store.Store, nonceStore httpauth.NonceStore,
	enableMetrics bool, m tpdiscmetrics.Metrics, dmsgAddr string, backupPath string) *API {
	if log == nil {
		log = logging.MustGetLogger("tp_disc")
	}

	api := &API{
		metrics:                     m,
		reqsInFlightCountMiddleware: metricsutil.NewRequestsInFlightCountMiddleware(),
		rateLimiter:                 NewPubKeyRateLimiter(30, 10), // 30 req/min with burst of 10
		store:                       s,
		reconcile:                   newReconcileThrottle(defaultReconcileRefreshGap, reconcileHeartbeatGap),
		startedAt:                   time.Now(),
		dmsgAddr:                    dmsgAddr,
		backupPath:                  backupPath,
		edgeRespCache:               newEdgeRespCache(edgeRespCacheTTL),
		wholeNetwork:                make(chan struct{}, 1),
	}

	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)
	r.Use(httputil.LimitBody(maxBodyBytes))
	// gzip only bodies over CompressMinBytes, as this router is also served over dmsg and small
	// bodies are smaller than the flate state (httputil.CompressMin).
	r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
	if enableMetrics {
		r.Use(api.reqsInFlightCountMiddleware.Handle)
		r.Use(metricsutil.RequestDurationMiddleware)
	}
	r.Use(httputil.SetLoggerMiddleware(log))

	// Authenticated endpoints (rate limited + auth)
	r.Group(func(r *httputil.Router) {
		r.Use(api.rateLimiter.Middleware())
		r.Use(httpauth.MakeMiddleware(nonceStore))

		r.Get("/transports/{ref}", byKind(map[string]http.HandlerFunc{"id": api.getTransportByID, "edge": api.getTransportByEdge}))
		r.Post("/transports/", api.registerTransport)
		r.Delete("/transports/{ref}", byKind(map[string]http.HandlerFunc{"id": api.deleteTransport}))
		r.Post("/transports/delete-batch", api.deleteTransportsBatch)
		r.Get("/v4/update", api.visorHeartbeat)

		// v3 registration takes bare []*transport.Entry, authenticated by SW-Sig, in the DHT shape.
		// /transports/ (v2) still works for older visors.
		r.Post("/v3/transports/", api.registerTransportV3)
	})

	// Public data endpoints (rate limited, no auth)
	r.Group(func(r *httputil.Router) {
		r.Use(api.rateLimiter.Middleware())

		r.Post("/transports/edges", api.getTransportsByEdges)
		r.Get("/all-transports", api.getAllTransports)

		// v3 read returns []*transport.Entry for an edge, the same shape as the DHT value under
		// SHA256(edgePK || "tp").
		r.Get("/v3/transports/{ref}", byKind(map[string]http.HandlerFunc{"edge": api.getTransportsByEdgeV3}))
		r.Get("/all-transports/stats", api.getAllTransportsStats)
		r.Get("/all-transports/per-key-stats", api.getAllTransportsPerKeyStats)
		r.Get("/transports/stats/{edge}", api.getTransportStats)
		r.Delete("/transports/deregister", api.deregisterTransport)

		// Bandwidth endpoints (legacy)
		r.Get("/bandwidth/transport/{id}", api.getTransportBandwidth)
		r.Get("/bandwidth/visor/{pk}", api.getVisorBandwidth)

		// Metrics endpoints (new consolidated API)
		r.Get("/metric", api.getNetworkMetric)
		r.Get("/metric/visor/{pks}", api.getVisorAggregateMetric)
		r.Get("/metrics", api.getAllTransportMetrics)
		r.Get("/metrics/{ids}", api.getTransportMetricsByIDs)
		r.Get("/metrics/visor/{pks}", api.getTransportMetricsByVisors)

		r.Get("/uptimes", api.getUptimes)
		r.Post("/uptimes", api.postUptimes)
		r.Get("/uptimes/transports", api.getTransportUptimes)
		r.Post("/uptimes/transports", api.postTransportUptimes)
		r.Get("/metrics/uptime", api.getNetworkTransportUptime)
		r.Get("/metrics/uptime/{ids}", api.getTransportUptimeByIDs)
		r.Get("/metrics/uptime/visor/{pks}", api.getTransportUptimeByVisors)
		r.Get("/version", api.getVersionStats)
		r.Get("/versions", api.getVersions)
		r.Get("/versions/{pks}", api.getVersionsByPKs)
	})

	// Infrastructure endpoints (no rate limiting, no auth)
	r.Get("/health", api.health)
	r.Get("/", api.ChartsPage)
	r.Get("/graph", api.GraphPage)
	r.Get("/graph/engine.wasm", netgraph.EngineWasm)
	r.Get("/graph/engine.js", netgraph.EngineLoader)
	r.Post("/statuses", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	})

	nonceHandler := &httpauth.NonceHandler{Store: nonceStore}
	r.Get("/security/nonces/{pk}", nonceHandler.ServeHTTP)

	// /uptime/* serves the service's own uptime store, without auth. The routes return 503 until
	// SetUptimeRecorder is called.
	r.Group(func(r *httputil.Router) {
		r.Get("/uptime/now", api.uptimeNow)
		r.Get("/uptime/sessions", api.uptimeSessions)
		r.Get("/uptime/timeline", api.uptimeTimeline)
		r.Get("/uptime/dates", api.uptimeDates)
	})

	api.Handler = r

	return api
}

// SetUptimeRecorder attaches the service's own uptime recorder. The first writer wins, and
// /uptime/* returns 503 until it is set.
func (api *API) SetUptimeRecorder(r *serviceuptime.Recorder) {
	api.uptimeMu.Lock()
	defer api.uptimeMu.Unlock()
	if api.uptimeRecorder == nil {
		api.uptimeRecorder = r
	}
}

func (api *API) getUptimeRecorder() *serviceuptime.Recorder {
	api.uptimeMu.RLock()
	defer api.uptimeMu.RUnlock()
	return api.uptimeRecorder
}

func (api *API) uptimeNow(w http.ResponseWriter, r *http.Request) {
	rec := api.getUptimeRecorder()
	if rec == nil {
		http.Error(w, "uptime recorder not configured", http.StatusServiceUnavailable)
		return
	}
	serviceuptime.CurrentSessionHandler(rec).ServeHTTP(w, r)
}

func (api *API) uptimeSessions(w http.ResponseWriter, r *http.Request) {
	rec := api.getUptimeRecorder()
	if rec == nil {
		http.Error(w, "uptime recorder not configured", http.StatusServiceUnavailable)
		return
	}
	serviceuptime.SessionsHandler(rec.Store()).ServeHTTP(w, r)
}

func (api *API) uptimeTimeline(w http.ResponseWriter, r *http.Request) {
	rec := api.getUptimeRecorder()
	if rec == nil {
		http.Error(w, "uptime recorder not configured", http.StatusServiceUnavailable)
		return
	}
	serviceuptime.TimelineHandler(rec.Store()).ServeHTTP(w, r)
}

func (api *API) uptimeDates(w http.ResponseWriter, r *http.Request) {
	rec := api.getUptimeRecorder()
	if rec == nil {
		http.Error(w, "uptime recorder not configured", http.StatusServiceUnavailable)
		return
	}
	serviceuptime.DatesHandler(rec.Store()).ServeHTTP(w, r)
}

// SetDHTMirror sets a mirror that publishes transport lists to the DHT.
func (api *API) SetDHTMirror(m interface {
	Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
	MirrorMany(subjectPKs []cipher.PubKey, entry any, seq uint64)
	Delete(subjectPK cipher.PubKey)
}) {
	api.dhtMirror = m
}

// mirrorEdges republishes each edge's full stored transport list after any store mutation,
// since the batch may not hold them all. Edges with none have their DHT target deleted.
func (api *API) mirrorEdges(ctx context.Context, edges map[cipher.PubKey]struct{}) {
	if api.dhtMirror == nil || len(edges) == 0 {
		return
	}
	seq := uint64(time.Now().UnixNano()) //nolint:gosec
	for edge := range edges {
		// Use the no-latency read because DHT consumers ignore Latency and hydrating it is costly.
		entries, err := api.store.GetTransportsByEdgeNoLatency(ctx, edge)
		if err != nil || len(entries) == 0 {
			api.dhtMirror.Delete(edge)
			continue
		}
		api.dhtMirror.Mirror(edge, entries, seq)
	}
}

// BackfillDHTMirror mirrors every edge PK's full transport list at startup, one DHT item per
// edge, so transports do not overwrite each other.
func (api *API) BackfillDHTMirror(ctx context.Context, log logging.FieldLogger) {
	if api.dhtMirror == nil {
		return
	}
	entries, err := api.store.GetAllTransports(ctx, false)
	if err != nil {
		log.WithError(err).Warn("DHT backfill: failed to list transports")
		return
	}
	byEdge := make(map[cipher.PubKey][]*transport.Entry)
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		for _, edge := range entry.Edges {
			byEdge[edge] = append(byEdge[edge], entry)
		}
	}
	mirrored := 0
	for edge, list := range byEdge {
		if ctx.Err() != nil {
			break
		}
		seq := uint64(time.Now().UnixNano()) //nolint:gosec
		api.dhtMirror.Mirror(edge, list, seq)
		mirrored++
	}
	log.WithField("edges", mirrored).WithField("transports", len(entries)).Info("DHT backfill complete")
}

// RunBackgroundTasks is function which runs periodic background tasks of API.
func (api *API) RunBackgroundTasks(ctx context.Context, logger logging.FieldLogger) {
	tpTicker := time.NewTicker(transportsCacheDelay)
	defer tpTicker.Stop()

	uptimesTicker := time.NewTicker(uptimesCacheDelay)
	defer uptimesTicker.Stop()

	backupTicker := time.NewTicker(backupTickerDelay)
	defer backupTicker.Stop()

	api.refreshTransportsCache(ctx, logger)
	// Deploys restart TPD more often than hourly, so the cleanup also runs
	// soon after start rather than waiting out its first tick.
	firstBackup := time.After(2 * time.Minute)
	api.refreshUptimesCache(ctx, logger)

	for {
		select {
		case <-ctx.Done():
			return
		case <-tpTicker.C:
			api.refreshTransportsCache(ctx, logger)
		case <-uptimesTicker.C:
			api.refreshUptimesCache(ctx, logger)
		case <-firstBackup:
			if err := api.store.BackupAndCleanOldBandwidth(ctx, api.backupPath); err != nil {
				logger.WithError(err).Error("failed to backup old bandwidth data")
			}
			api.archiveTimelines(ctx, logger)
		case <-backupTicker.C:
			if err := api.store.BackupAndCleanOldBandwidth(ctx, api.backupPath); err != nil {
				logger.WithError(err).Error("failed to backup old bandwidth data")
			}
			api.archiveTimelines(ctx, logger)
		}
	}
}

// refreshUptimesCache fetches visor data from the store and caches both v1 and v2 formats.
func (api *API) refreshUptimesCache(ctx context.Context, logger logging.FieldLogger) {
	uptimes, err := api.store.GetAllVisorSummaries(ctx, false, false)
	if err != nil {
		logger.WithError(err).Error("failed to refresh uptimes cache")
		return
	}
	uptimesV2, err := api.store.GetAllVisorSummaries(ctx, true, false)
	if err != nil {
		logger.WithError(err).Error("failed to refresh uptimes v2 cache")
		return // the last copy stays, since one without days would cost visors their reward
	}
	api.uptimesMu.Lock()
	api.uptimesCache = uptimes
	api.uptimesV2Cache = uptimesV2
	api.uptimesMu.Unlock()
}

// getUptimesFromCache returns the cached v1 uptimes data.
func (api *API) getUptimesFromCache() []store.VisorSummary {
	api.uptimesMu.RLock()
	defer api.uptimesMu.RUnlock()
	return api.uptimesCache
}

// getUptimesV2FromCache returns the cached v2 uptimes data (with version and daily).
func (api *API) getUptimesV2FromCache() []store.VisorSummary {
	api.uptimesMu.RLock()
	defer api.uptimesMu.RUnlock()
	return api.uptimesV2Cache
}

func (api *API) log(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

// Error is the object returned to the client when there's an error.
type Error struct {
	Error string `json:"error"`
}

func (api *API) renderError(w http.ResponseWriter, r *http.Request, code int, err error) {
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(&Error{Error: err.Error()}); err != nil {
		api.log(r).WithError(err).Warn("Failed to encode error")
	}
}

// ServeHTTP implements http.Handler.
func (api *API) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var status int

	switch err {
	case ErrEmptyPubKey, ErrEmptyTransportID, ErrInvalidTransportID, ErrInvalidPubKey:
		status = http.StatusBadRequest
	case store.ErrTransportNotFound:
		status = http.StatusNotFound
	case store.ErrAlreadyRegistered:
		status = http.StatusConflict
	case context.DeadlineExceeded:
		status = http.StatusRequestTimeout
	}

	// we still haven't found the error
	if status == 0 {
		if _, ok := err.(*json.SyntaxError); ok {
			status = http.StatusBadRequest
		} else if httputil.BodyTooLarge(err) {
			status = http.StatusRequestEntityTooLarge
		}
	}

	// we fallback to 500
	if status == 0 {
		status = http.StatusInternalServerError
	}

	if status != http.StatusNotFound {
		api.log(r).WithError(err).WithField("status", http.StatusText(status)).Warn()
	}

	api.renderError(w, r, status, err)
}

// refreshTransportsCache loads all transports from Redis into memory and updates metrics.
func (api *API) refreshTransportsCache(ctx context.Context, logger logging.FieldLogger) {
	entries, err := api.store.GetAllTransports(ctx, true)
	if err != nil {
		logger.WithError(err).Error("failed to refresh transports cache")
		return
	}

	// Pre-compute the filtered variant (no self-transports)
	var filtered []*transport.Entry
	counts := make(map[types.Type]int)
	for _, e := range entries {
		counts[e.Type]++
		if e.Edges[0] != e.Edges[1] {
			filtered = append(filtered, e)
		}
	}

	api.transportsMu.Lock()
	api.transportsCache = entries
	api.transportsCacheFiltered = filtered
	api.transportsCacheAt = time.Now().UTC()
	api.transportsMu.Unlock()

	api.metrics.SetTPCounts(counts)
}

// getTransportsFromCache returns the cached transports, optionally filtering self-transports.
// Returns nil if the cache has not been initialized yet (caller should fall back to the store).
func (api *API) getTransportsFromCache(selfTransports bool) []*transport.Entry {
	entries, _ := api.transportsSnapshot(selfTransports)
	return entries
}

// transportsSnapshot returns the cached transports and their fill time, zero when cold. The
// stats endpoints agree only on one snapshot, and the stamp shows it (skycoin/skywire#4513).
func (api *API) transportsSnapshot(selfTransports bool) ([]*transport.Entry, time.Time) {
	api.transportsMu.RLock()
	defer api.transportsMu.RUnlock()
	if api.transportsCache == nil {
		return nil, time.Time{}
	}
	if selfTransports {
		return api.transportsCache, api.transportsCacheAt
	}
	return api.transportsCacheFiltered, api.transportsCacheAt
}

// Snapshot headers, absent on a cold-cache response since that body shares no snapshot.
const (
	// SnapshotAtHeader carries the RFC3339Nano instant the serving snapshot
	// was filled. Two bodies with the same value are two views of one set.
	SnapshotAtHeader = "X-Tpd-Snapshot-At"
	// SnapshotTransportsHeader carries the snapshot's transport count, so the per-key body can be
	// checked against its own aggregate.
	SnapshotTransportsHeader = "X-Tpd-Snapshot-Transports"
)

// setSnapshotHeaders stamps a response with the snapshot it was derived from.
func setSnapshotHeaders(w http.ResponseWriter, at time.Time, total int) {
	if at.IsZero() {
		return
	}
	w.Header().Set(SnapshotAtHeader, at.Format(time.RFC3339Nano))
	w.Header().Set(SnapshotTransportsHeader, strconv.Itoa(total))
}

// SetEntryTimeout gives the API the store's entry TTL, so CXO reconcile refreshes an
// unchanged entry a third of the way through it (see reconcileThrottle).
func (api *API) SetEntryTimeout(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	api.reconcile.setRefreshGap(ttl / 3)
}

// SeedReconcile makes CXO reconcile touch, not rewrite, stored transports after a restart.
// Call after SetEntryTimeout, only if GetAllTransports reads from memory.
func (api *API) SeedReconcile(ctx context.Context) error {
	entries, err := api.store.GetAllTransports(ctx, true)
	if err != nil && !errors.Is(err, store.ErrTransportNotFound) {
		return err
	}
	api.reconcile.seed(time.Now(), entries)
	return nil
}

// byKind serves paths like /transports/edge:<pk>. A ServeMux wildcard fills a whole segment,
// so the kind is split off and the value set as the path value of that name.
func byKind(handlers map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		kind, value, ok := strings.Cut(r.PathValue("ref"), ":")
		h := handlers[kind]
		if !ok || h == nil {
			http.NotFound(w, r)
			return
		}
		r.SetPathValue(kind, value)
		h(w, r)
	}
}

// archiveTimelines writes settled days of per-transport uptime timelines to
// disk before they leave redis, when the store keeps an archive.
func (api *API) archiveTimelines(ctx context.Context, logger logging.FieldLogger) {
	ta, ok := api.store.(interface {
		ArchiveTransportTimelines(context.Context, time.Time) error
	})
	if !ok {
		return
	}
	if err := ta.ArchiveTransportTimelines(ctx, time.Now()); err != nil {
		logger.WithError(err).Error("failed to archive per-transport uptime timelines")
	}
}
