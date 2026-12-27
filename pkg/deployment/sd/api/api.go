// Package api pkg/deployment/sd/api/api.go c3-net-discovery
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	sdmetrics "github.com/skycoin/skywire/pkg/deployment/sd/metrics"
	"github.com/skycoin/skywire/pkg/deployment/sd/store"
	"github.com/skycoin/skywire/pkg/geo"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/servicedisc"
)

var (
	// ErrInvalidJSON is returned when json sent is invalid.
	ErrInvalidJSON = errors.New("invalid json")
	// ErrPKMismatch is returned on a PK mismatch.
	ErrPKMismatch = errors.New("using public key other than your own is forbidden")
	// ErrVisorVersionIsTooOld returned when visor version is too old
	ErrVisorVersionIsTooOld = errors.New("visor version is too old")
	// ErrMissingType is returned when there is no type in request.
	ErrMissingType = errors.New("missing service type in request")
	// ErrFailedToGetGeoData is returned when we are unable to get the geo data.
	ErrFailedToGetGeoData = errors.New("failed to get visor data")
)

const (
	httpTimeout       = 30 * time.Second
	uptimesCacheDelay = 5 * time.Minute
)

// HealthCheckResponse is the /health body every service shares.
type HealthCheckResponse = httputil.HealthCheckResponse

// WhitelistPKs holds the keys allowed to call the bulk deregistration endpoint.
var WhitelistPKs = httpauth.NewWhitelist()

// API represents the service-discovery API.
type API struct {
	// Stats, when set, adds the process and traffic charts to the status page.
	Stats *charts.ServiceStats

	// Handler is the router, built once in New and not per request.
	http.Handler

	log                         logging.FieldLogger
	db                          store.Store
	metrics                     sdmetrics.Metrics
	enableMetrics               bool
	reqsInFlightCountMiddleware *metricsutil.RequestsInFlightCountMiddleware
	nonceDB                     httpauth.NonceStore
	geoFromIP                   geo.LocationDetails
	startedAt                   time.Time
	dmsgAddr                    string
	DmsgServers                 httputil.DmsgServerList

	// uptimes caches are refreshed every uptimesCacheDelay.
	uptimesCache   []store.VisorSummary
	uptimesV2Cache []store.VisorSummary
	uptimesMu      sync.RWMutex

	// dhtMirror mirrors each visor's full service list to the DHT under SHA256(pk || "svc"), so
	// types do not overwrite each other. Delete runs when a visor has no services left.
	dhtMirror interface {
		Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
		Delete(subjectPK cipher.PubKey)
	}

	// cxoPublisher mirrors register and deregister events into a CXO feed. It is nil if not
	// started, so callers check for nil and the HTTP path always works.
	cxoPublisher atomic.Pointer[ServicesCXOPublisher]

	// chartsPage is set once StartCharts runs; until then / answers 404.
	chartsPage atomic.Pointer[charts.Page]
}

// SetDHTMirror sets a mirror that publishes per-visor service lists to
// the DHT on every registration and clears them on full deregistration.
func (a *API) SetDHTMirror(m interface {
	Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
	Delete(subjectPK cipher.PubKey)
}) {
	a.dhtMirror = m
}

// SetServicesCXOPublisher installs the publisher that mirrors register and deregister events
// into a CXO feed. Pass nil to disable.
func (a *API) SetServicesCXOPublisher(p *ServicesCXOPublisher) {
	a.cxoPublisher.Store(p)
}

// WarmCXOFromStore fills the CXO tree from the store, else subscribers time out after a
// restart. Call it after SetServicesCXOPublisher and before SD is ready. Returns the count.
func (a *API) WarmCXOFromStore(ctx context.Context) int {
	if a == nil || a.cxoPublisher.Load() == nil {
		return 0
	}
	types := []string{
		servicedisc.ServiceTypeVisor,
		servicedisc.ServiceTypeVPN,
		servicedisc.ServiceTypeProxy,
		servicedisc.ServiceTypeSkysocks,
		servicedisc.ServiceTypeCoin,
	}
	var n int
	for _, sType := range types {
		readAt := time.Now()
		services, herr := a.db.Services(ctx, sType, "", "")
		if herr != nil {
			a.log.WithField("type", sType).WithError(herr).Warn("CXO warm: failed to list services from store")
			continue
		}
		a.cxoPublisher.Load().ReplaceType(sType, services, readAt)
		n += len(services)
	}
	if n > 0 {
		// Debug, not Info, because this runs on a periodic republish ticker.
		a.log.WithField("entries", n).Debug("CXO warm: (re)populated publisher tree from store")
	}
	return n
}

// mirrorVisorServices republishes a visor's full service list after any registration or
// deletion. An empty list triggers Delete so no stale record stays.
func (a *API) mirrorVisorServices(ctx context.Context, pk cipher.PubKey) {
	if a.dhtMirror == nil {
		return
	}
	services, herr := a.db.ServicesByPK(ctx, pk)
	if herr != nil || len(services) == 0 {
		a.dhtMirror.Delete(pk)
		return
	}
	a.dhtMirror.Mirror(pk, services, uint64(time.Now().UnixNano())) //nolint:gosec
}

// BackfillDHTMirror mirrors the full service list of every visor with a service, one DHT item
// per visor, matching HTTP discovery.
func (a *API) BackfillDHTMirror(ctx context.Context, log logging.FieldLogger) {
	if a.dhtMirror == nil {
		return
	}
	byPK := make(map[cipher.PubKey][]servicedisc.Service)
	var total int
	for _, sType := range []string{"vpn", "visor", "skysocks"} {
		services, sErr := a.db.Services(ctx, sType, "", "")
		if sErr != nil {
			log.WithError(sErr).WithField("type", sType).Warn("DHT backfill: failed to list services")
			continue
		}
		total += len(services)
		for i := range services {
			pk := services[i].Addr.PubKey()
			byPK[pk] = append(byPK[pk], services[i])
		}
	}
	mirrored := 0
	for pk, list := range byPK {
		if ctx.Err() != nil {
			break
		}
		a.dhtMirror.Mirror(pk, list, uint64(time.Now().UnixNano())) //nolint:gosec
		mirrored++
	}
	log.WithField("visors", mirrored).WithField("services", total).Info("DHT backfill complete")
}

// New creates an API.
func New(log logging.FieldLogger, db store.Store, nonceDB httpauth.NonceStore,
	enableMetrics bool, m sdmetrics.Metrics, dmsgAddr, geoipURL string) *API {
	api := &API{
		log:                         log,
		db:                          db,
		metrics:                     m,
		enableMetrics:               enableMetrics,
		reqsInFlightCountMiddleware: metricsutil.NewRequestsInFlightCountMiddleware(),
		nonceDB:                     nonceDB,
		geoFromIP:                   geo.MakeIPDetails(log, geoipURL),
		startedAt:                   time.Now(),
		dmsgAddr:                    dmsgAddr,
	}
	api.Handler = api.newRouter()
	return api
}

// maxBodyBytes caps a request body. Every legitimate body here is under
// 100 KiB, the largest a key list of all ~1150 visors (2026-10-05).
const maxBodyBytes = 1 << 20

// newRouter builds the router. New calls it once after every field it reads is set, and those
// never change, so the handler is safe for concurrent use.
func (a *API) newRouter() *httputil.Router {
	r := httputil.NewRouter()
	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(a.log))
	r.Use(httputil.Recoverer)
	r.Use(httputil.LimitBody(maxBodyBytes))
	// gzip only bodies over CompressMinBytes, as small ones are smaller than the flate state
	// that would compress them (httputil.CompressMin).
	r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
	if a.enableMetrics {
		r.Use(a.reqsInFlightCountMiddleware.Handle)
		r.Use(metricsutil.RequestDurationMiddleware)
	}
	r.Use(httputil.SetLoggerMiddleware(a.log))
	r.Use(httputil.Timeout(httpTimeout))

	r.Use(httputil.CORS(httputil.CORSOptions{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token"},
		ExposedHeaders: []string{"Link"},
		MaxAge:         300,
	}))

	r.Route("/api", func(r *httputil.Router) {
		r.Get("/services", a.getEntries)
		r.Get("/services/{addr}", a.getEntry)

		r.Group(func(r *httputil.Router) {
			if a.nonceDB != nil {
				r.Use(httpauth.MakeMiddleware(a.nonceDB))
			}
			r.Post("/services", a.postEntry)
			r.Delete("/services/{addr}", a.delEntry)
		})

		r.Delete("/services/deregister/{type}", a.deregisterEntry)
	})

	r.Get("/uptimes", a.getUptimes)
	r.Post("/uptimes", a.postUptimes)
	r.Get("/health", a.health)
	r.Get("/", a.ChartsPage)

	if a.nonceDB != nil {
		handler := &httpauth.NonceHandler{Store: a.nonceDB}
		r.Get("/security/nonces/{pk}", handler.ServeHTTP)
	}

	return r
}

// RunBackgroundTasks is goroutine which runs in background periodic tasks of skycoin-service-discovery.
func (a *API) RunBackgroundTasks(ctx context.Context, log logging.FieldLogger) {
	stateTicker := time.NewTicker(time.Second * 10)
	defer stateTicker.Stop()

	uptimesTicker := time.NewTicker(uptimesCacheDelay)
	defer uptimesTicker.Stop()

	a.updateInternalState(ctx, log)
	a.refreshUptimesCache(ctx, log)

	for {
		select {
		case <-ctx.Done():
			return
		case <-stateTicker.C:
			a.updateInternalState(ctx, log)
		case <-uptimesTicker.C:
			a.refreshUptimesCache(ctx, log)
		}
	}
}

// refreshUptimesCache fetches visor summaries and caches v1 and v2 formats.
func (a *API) refreshUptimesCache(ctx context.Context, logger logging.FieldLogger) {
	uptimes, err := a.db.GetAllVisorSummaries(ctx, false, false)
	if err != nil {
		logger.WithError(err).Error("failed to refresh uptimes cache")
		return
	}
	uptimesV2, err := a.db.GetAllVisorSummaries(ctx, true, false)
	if err != nil {
		logger.WithError(err).Error("failed to refresh uptimes v2 cache")
		return // the last copy stays, since one without days would cost visors their reward
	}
	a.uptimesMu.Lock()
	a.uptimesCache = uptimes
	a.uptimesV2Cache = uptimesV2
	a.uptimesMu.Unlock()
}

func (a *API) getUptimesFromCache() []store.VisorSummary {
	a.uptimesMu.RLock()
	defer a.uptimesMu.RUnlock()
	return a.uptimesCache
}

func (a *API) getUptimesV2FromCache() []store.VisorSummary {
	a.uptimesMu.RLock()
	defer a.uptimesMu.RUnlock()
	return a.uptimesV2Cache
}

func (a *API) updateInternalState(ctx context.Context, logger logging.FieldLogger) {
	serviceTypesCount, err := a.db.CountServiceTypes(ctx)
	if err != nil {
		logger.WithError(err).Errorf("failed to get service types count")
		return
	}
	vpnCount, err := a.db.CountServices(ctx, servicedisc.ServiceTypeVPN)
	if err != nil {
		logger.WithError(err).Errorf("failed to get vpn count")
		return
	}
	visorCount, err := a.db.CountServices(ctx, servicedisc.ServiceTypeVisor)
	if err != nil {
		logger.WithError(err).Errorf("failed to get visor count")
		return
	}
	proxyCount, err := a.db.CountServices(ctx, servicedisc.ServiceTypeSkysocks)
	if err != nil {
		logger.WithError(err).Errorf("failed to get proxy count")
		return
	}

	a.metrics.SetServiceTypesCount(serviceTypesCount)
	a.metrics.SetServicesRegByTypeCount(vpnCount + visorCount + proxyCount)
	a.metrics.SetServiceTypeVPNCount(vpnCount)
	a.metrics.SetServiceTypeVisorCount(visorCount)
	a.metrics.SetServiceTypeSkysocksCount(proxyCount)
}

// Public endpoints.

func (a *API) getEntries(w http.ResponseWriter, r *http.Request) {

	sType := r.URL.Query().Get("type")
	if sType == "" {
		a.log.Error(ErrMissingType.Error())
		a.writeError(w, r, http.StatusBadRequest, ErrMissingType.Error())
		return
	}

	if sType == servicedisc.ServiceTypeProxy {
		sType = servicedisc.ServiceTypeSkysocks
	}

	version := r.URL.Query().Get("version")
	country := r.URL.Query().Get("country")
	quantity := r.URL.Query().Get("quantity")

	services, sErr := a.db.Services(r.Context(), sType, version, country)
	if sErr != nil {
		a.writeError(w, r, sErr.HTTPStatus, sErr.Err)
		sErr.Log(a.log)
		return
	}

	if quantity != "" {
		quantity, err := strconv.Atoi(quantity)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, errors.New("quantity must be integer"))
			return
		}

		if quantity > 0 && len(services) > quantity {
			services = sampleRandom(services, quantity)
		}
	}

	httputil.WriteJSON(w, r, http.StatusOK, services)
}

func (a *API) getEntry(w http.ResponseWriter, r *http.Request) {
	sType := r.URL.Query().Get("type")
	if sType == "" {
		a.log.Error(ErrMissingType.Error())
		a.writeError(w, r, http.StatusBadRequest, ErrMissingType.Error())
		return
	}

	if sType == servicedisc.ServiceTypeProxy {
		sType = servicedisc.ServiceTypeSkysocks
	}

	serviceAddr, err := serviceAddrFromParam(r)
	if err != nil {
		a.log.Error(err)
		a.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	service, sErr := a.db.Service(r.Context(), sType, serviceAddr)
	if sErr != nil {
		sErr.Log(a.log)
		a.writeError(w, r, sErr.HTTPStatus, sErr.Err)
		return
	}
	httputil.WriteJSON(w, r, http.StatusOK, service.Public())
}

// Auth-protected endpoints.

func (a *API) postEntry(w http.ResponseWriter, r *http.Request) {
	var se servicedisc.Service
	var err error

	if err := httputil.ReadJSON(r, &se); err != nil {
		a.log.WithError(err).Error("Failed to parse json")
		a.writeError(w, r, http.StatusBadRequest, ErrInvalidJSON.Error())
		return
	}

	host := httpauth.GetRemoteAddrLB(r)

	if se.Geo == nil {
		se.Geo, err = a.geoFromIP(net.ParseIP(host))
		if err != nil {
			// Geo is best-effort for non-visor entries, so a failed lookup must not block registration.
			// Visor entries still require resolvable geo.
			if se.Type == servicedisc.ServiceTypeVisor {
				a.log.WithError(ErrFailedToGetGeoData).Errorf("Failed to get geo data for host %q", host)
				a.writeError(w, r, http.StatusInternalServerError, ErrFailedToGetGeoData.Error())
				return
			}
			a.log.WithError(err).Infof("Registering %s service for host %q without geo data", se.Type, host)
			se.Geo = nil
		}
	}
	if a.nonceDB != nil {
		if pk := httpauth.PKFromCtx(r.Context()); pk != se.Addr.PubKey() {
			a.log.WithError(ErrPKMismatch).Error("Failed to get pk from request")
			a.writeError(w, r, http.StatusForbidden, ErrPKMismatch.Error())
			return
		}
	}

	if !servicedisc.ServiceTypeKnown(se.Type) {
		a.writeError(w, r, http.StatusBadRequest, "unknown service type")
		return
	}
	if se.Type == servicedisc.ServiceTypeVPN || se.Type == servicedisc.ServiceTypeSkysocks {
		if se.Version == "" {
			a.log.Error(ErrVisorVersionIsTooOld.Error())
			a.writeError(w, r, http.StatusForbidden, ErrVisorVersionIsTooOld.Error())
			return
		}
	}

	if se.Type == servicedisc.ServiceTypeVisor {
		if !ipIsPublic(se, host) {
			a.log.Error(servicedisc.ErrVisorUnreachable.Error())
			a.writeError(w, r, http.StatusForbidden, servicedisc.ErrVisorUnreachable.Error())
			return
		}
		// There is no dmsg probe gate, since a transient failure kept a visor out of SD. The public
		// IP check enforces reachability, and the route finder catches setup failures.
	}

	// Combined service update + heartbeat in a single Redis pipeline.
	// Halves Redis round-trips (11 commands in 1 pipeline instead of 2).
	if sErr := a.db.UpdateServiceAndHeartbeat(r.Context(), &se, se.Version); sErr != nil {
		sErr.Log(a.log)
		a.writeError(w, r, sErr.HTTPStatus, sErr.Err)
		return
	}

	// Mirror the visor's FULL service list (not just this new entry) so
	// the DHT target holds the same set as HTTP discovery for this PK.
	a.mirrorVisorServices(r.Context(), se.Addr.PubKey())
	// CXO mirror — best-effort, no-op if the publisher failed to
	// start (no DMSG).
	a.cxoPublisher.Load().PutEntry(&se)

	httputil.WriteJSON(w, r, http.StatusOK, &se)
}

func (a *API) delEntry(w http.ResponseWriter, r *http.Request) {
	sType := r.URL.Query().Get("type")
	if sType == "" {
		a.log.Error(ErrMissingType)
		a.writeError(w, r, http.StatusBadRequest, ErrMissingType.Error())
		return
	}

	serviceAddr, err := serviceAddrFromParam(r)
	if err != nil {
		a.log.Error(err)
		a.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	if a.nonceDB != nil {
		if pk := httpauth.PKFromCtx(r.Context()); pk != serviceAddr.PubKey() {
			a.log.WithError(ErrPKMismatch).Error("service address does not have public key of auth header")
			a.writeError(w, r, http.StatusForbidden, ErrPKMismatch.Error())
			return
		}
	}

	if sErr := a.db.DeleteService(r.Context(), sType, serviceAddr); sErr != nil {
		sErr.Log(a.log)
		a.writeError(w, r, sErr.HTTPStatus, sErr.Err)
		return
	}
	a.mirrorVisorServices(r.Context(), serviceAddr.PubKey())
	a.cxoPublisher.Load().DelEntry(sType, serviceAddr.PubKey())
	httputil.WriteJSON(w, r, http.StatusOK, true)
}

func (a *API) deregisterEntry(w http.ResponseWriter, r *http.Request) {
	a.log.Info("Deregistration process started.")
	if _, status, err := WhitelistPKs.Authorize(r); err != nil {
		a.log.WithError(err).Error("Deregistration process interrupt.")
		w.WriteHeader(status)
		return
	}

	// read keys
	keys, err := httpauth.ReadKeyList(r)
	if err != nil {
		a.log.WithError(err).Error("Deregistration process interrupt.")
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// check sType
	sType := r.PathValue("type")
	if sType == "" {
		a.log.WithError(ErrMissingType).WithField("Step", "Checking type").Error("Deregistration process interrupt.")
		a.writeError(w, r, http.StatusBadRequest, ErrMissingType.Error())
		return
	}

	// delete dead services
	for _, key := range keys {
		serviceAddr := servicedisc.NewSWAddr(key, 0)
		if sErr := a.db.DeleteService(r.Context(), sType, serviceAddr); sErr != nil {
			a.log.WithFields(logging.Fields{"PK": key.Hex(), "Step": "Delete Service"}).Error("Deregistration process interrupt.")
			sErr.Log(a.log)
			a.writeError(w, r, sErr.HTTPStatus, sErr.Err)
			return
		}
		a.mirrorVisorServices(r.Context(), key)
		a.cxoPublisher.Load().DelEntry(sType, key)
	}
	a.log.WithFields(logging.Fields{"Number of Keys": len(keys), "Keys": keys, "Type": sType}).Info("Deregistration process completed.")
	httputil.WriteJSON(w, r, http.StatusOK, true)
}

func (a *API) writeError(w http.ResponseWriter, r *http.Request, status int, err string) {
	tes := &servicedisc.HTTPError{
		HTTPStatus: status,
		Err:        err,
	}
	httputil.WriteJSON(w, r, status, tes)
}

// Uptimes endpoint.

// GET /uptimes. v=v2 adds version and daily percentages, v=v3 adds 288-char day timelines.
// visors is a semicolon-separated PK list, required for v3.
func (a *API) getUptimes(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("v")
	visorsParam := r.URL.Query().Get("visors")

	// v3 is computed on-demand (timeline bitmaps are expensive for all visors).
	if version == "v3" {
		a.getUptimesV3(w, r, visorsParam)
		return
	}

	if version == "v2" {
		uptimes := a.getUptimesV2FromCache()
		if uptimes == nil {
			uptimes = []store.VisorSummary{}
		}
		if visorsParam != "" {
			uptimes = filterByPKs(uptimes, visorsParam)
		}
		httputil.WriteJSON(w, r, http.StatusOK, uptimes)
		return
	}

	uptimes := a.getUptimesFromCache()
	if uptimes == nil {
		uptimes = []store.VisorSummary{}
	}
	if visorsParam != "" {
		uptimes = filterByPKs(uptimes, visorsParam)
	}
	httputil.WriteJSON(w, r, http.StatusOK, uptimes)
}

// getUptimesV3 computes v3 responses on-demand for specific PKs.
func (a *API) getUptimesV3(w http.ResponseWriter, r *http.Request, visorsParam string) {
	all := a.getUptimesV2FromCache()
	if all == nil {
		all = []store.VisorSummary{}
	}

	filtered := slices.Clone(all) // the timelines go into this copy, not into the cache
	if visorsParam != "" {
		filtered = filterByPKs(all, visorsParam)
	}

	now := time.Now().UTC()
	for i := range filtered {
		pkHex := filtered[i].PK.Hex()
		filtered[i].Timeline = a.db.GetDailyTimeline(r.Context(), pkHex, now)
	}

	httputil.WriteJSON(w, r, http.StatusOK, filtered)
}

// bulkUptimesRequest is the JSON body of POST /uptimes, which avoids URL length limits when
// querying many PKs.
type bulkUptimesRequest struct {
	PKs     []string `json:"pks"`
	Version string   `json:"v,omitempty"`
}

// POST /uptimes — bulk visor uptime query.
// Body: {"pks": ["pk1","pk2",...], "v": "v2"}
func (a *API) postUptimes(w http.ResponseWriter, r *http.Request) {
	var req bulkUptimesRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	visorsParam := strings.Join(req.PKs, ";")
	switch req.Version {
	case "v3":
		a.getUptimesV3(w, r, visorsParam)
	default:
		var uptimes []store.VisorSummary
		if req.Version == "v2" {
			uptimes = a.getUptimesV2FromCache()
		} else {
			uptimes = a.getUptimesFromCache()
		}
		if uptimes == nil {
			uptimes = []store.VisorSummary{}
		}
		if visorsParam != "" {
			uptimes = filterByPKs(uptimes, visorsParam)
		}
		httputil.WriteJSON(w, r, http.StatusOK, uptimes)
	}
}

// filterByPKs filters a VisorSummary slice to only include entries whose
// PK hex matches one of the semicolon-separated PKs.
func filterByPKs(summaries []store.VisorSummary, pksParam string) []store.VisorSummary {
	want := make(map[string]struct{})
	for pk := range strings.SplitSeq(pksParam, ";") {
		pk = strings.TrimSpace(pk)
		if pk != "" {
			want[pk] = struct{}{}
		}
	}
	var result []store.VisorSummary
	for _, s := range summaries {
		if _, ok := want[s.PK.Hex()]; ok {
			result = append(result, s)
		}
	}
	if result == nil {
		result = []store.VisorSummary{}
	}
	return result
}

// Health endpoint.

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, HealthCheckResponse{
		ServiceName: "service-discovery",
		BuildInfo:   info,
		StartedAt:   a.startedAt,
		DmsgAddr:    a.dmsgAddr,
		DmsgServers: a.DmsgServers.Load(),
	})
}

// Helpers.

func ipIsPublic(se servicedisc.Service, remoteIP string) bool {
	return slices.Contains(se.LocalIPs, remoteIP)
}

func serviceAddrFromParam(r *http.Request) (servicedisc.SWAddr, error) {
	const key = "addr"
	var addr servicedisc.SWAddr
	err := addr.UnmarshalText([]byte(r.PathValue(key)))
	return addr, err
}

func sampleRandom(services []servicedisc.Service, n int) []servicedisc.Service {
	result := make([]servicedisc.Service, len(services))
	copy(result, services)
	//nolint:gosec // non-crypto random sampling for load distribution across services, not security-sensitive
	rand.Shuffle(len(result), func(i, j int) {
		result[i], result[j] = result[j], result[i]
	})
	return result[:n]
}
