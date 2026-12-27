// Package api pkg/deployment/rf/api/api.go c3-net-routing
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	routeFinder "github.com/skycoin/skywire/pkg/deployment/rf/store"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
)

// maxNumberOfRoutes is the default routes per edge when RouteOptions.NumRoutes is unset,
// as with older clients.
const maxNumberOfRoutes = 3

// routesCeiling bounds RouteOptions.NumRoutes, since BFS work grows with the count.
const routesCeiling = 20

// Limits of one request, which anybody may send.
const (
	maxHopsSearched = 10
	maxEdges        = 100
	requestTimeout  = time.Minute
)

// API represents the api of the route-finder service.
type API struct {
	// Stats, when set, adds the process and traffic charts to the status page.
	Stats *charts.ServiceStats

	http.Handler
	reqsInFlightCountMiddleware *metricsutil.RequestsInFlightCountMiddleware
	store                       store.Store
	graphCache                  *routeFinder.GraphCache
	startedAt                   time.Time
	dmsgAddr                    string
	DmsgServers                 httputil.DmsgServerList

	stats      requestStats
	chartsPage atomic.Pointer[charts.Page]
}

// HealthCheckResponse is the /health body every service shares.
type HealthCheckResponse = httputil.HealthCheckResponse

// maxBodyBytes caps a request body. A route request is a few edge pairs and
// options, well under 1 KiB.
const maxBodyBytes = 1 << 20

// New creates a new api
func New(s store.Store, logger logging.FieldLogger, enableMetrics bool, dmsgAddr string) *API {
	api := &API{
		reqsInFlightCountMiddleware: metricsutil.NewRequestsInFlightCountMiddleware(),
		store:                       s,
		graphCache:                  routeFinder.NewGraphCache(s, routeFinder.DefaultCacheRefresh, logger),
		startedAt:                   time.Now(),
		dmsgAddr:                    dmsgAddr,
	}
	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(logger))
	r.Use(httputil.Recoverer)
	r.Use(httputil.LimitBody(maxBodyBytes))
	// Gzip only bodies over CompressMinBytes, since small ones are smaller than the flate
	// state (httputil.CompressMin).
	r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
	if enableMetrics {
		r.Use(api.reqsInFlightCountMiddleware.Handle)
		r.Use(metricsutil.RequestDurationMiddleware)
	}
	r.Use(httputil.SetLoggerMiddleware(logger))

	// routes
	r.Post("/routes", api.getPairedRoutes)
	r.Get("/health", api.health)
	r.Get("/", api.ChartsPage)

	api.Handler = r

	return api
}

func (a *API) log(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

// ShareTransportsFrom builds the graph from an in-process TPD's live set on the redis at
// url (GraphCache.ShareFrom). Call before StartGraphCache.
func (a *API) ShareTransportsFrom(url string) { a.graphCache.ShareFrom(url) }

// StartGraphCache keeps one shared full graph bound to ctx. Until the first build,
// requests build per source. Call once at server start.
func (a *API) StartGraphCache(ctx context.Context) {
	go a.graphCache.Run(ctx)
}

// getPairedRoutes handles POST /routes, returning forward and reverse routes for "edges"
// [src, dst] with optional "opts" min_hops and max_hops.
func (a *API) getPairedRoutes(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		a.handleError(w, r, http.StatusBadRequest, err)
		return
	}

	var grr rfclient.FindRoutesRequest
	if err := json.Unmarshal(body, &grr); err != nil {
		a.handleError(w, r, http.StatusBadRequest, err)
		return
	}
	start := time.Now()
	defer func() { a.stats.request(len(grr.Edges), time.Since(start)) }()

	defer func() {
		if err := r.Body.Close(); err != nil {
			a.log(r).WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if len(grr.Edges) > maxEdges {
		a.handleError(w, r, http.StatusBadRequest, fmt.Errorf("%d routes asked, at most %d are answered", len(grr.Edges), maxEdges))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	maxHops := maxHopsSearched
	var minHops int
	numRoutes := maxNumberOfRoutes
	if grr.Opts != nil {
		minHops = min(int(grr.Opts.MinHops), maxHopsSearched)
		if grr.Opts.MaxHops > 0 {
			maxHops = min(int(grr.Opts.MaxHops), maxHopsSearched)
		}
		// Honor the caller's requested route count (mux degree +
		// headroom), bounded by routesCeiling. Zero keeps the default.
		if grr.Opts.NumRoutes > 0 {
			numRoutes = min(int(grr.Opts.NumRoutes), routesCeiling)
		}
	}

	// Use the shared cached graph to avoid walking the store per request. Before its first
	// build, fall back to the per-source build.
	fullGraph := a.graphCache.Get()

	graphs := make(map[cipher.PubKey]*routeFinder.Graph)
	for _, edge := range grr.Edges {
		srcPK := edge[0]
		if _, ok := graphs[srcPK]; ok {
			continue
		}
		if fullGraph != nil {
			graphs[srcPK] = fullGraph
			continue
		}
		graph, err := routeFinder.NewGraphWithDepth(ctx, a.store, srcPK, maxHops)
		if err != nil {
			if err == store.ErrTransportNotFound {
				a.stats.miss()
				a.handleError(w, r, http.StatusNotFound, err)
				return
			}
			a.log(r).WithError(err).Errorf("Error creating graph for src %s", srcPK)
			a.stats.error()
			a.handleError(w, r, http.StatusInternalServerError, err)
			return
		}
		graphs[srcPK] = graph
	}

	routes := make(map[routing.PathEdges][][]routing.Hop)
	for _, edge := range grr.Edges {
		srcPK := edge[0]
		dstPK := edge[1]
		graph := graphs[srcPK]

		// Weight by latency by default, since the graph already carries measured edge latency.
		forwardRoutes, err := graph.GetRouteWeighted(ctx, srcPK, dstPK, minHops, maxHops, numRoutes, true)
		if err != nil {
			a.stats.miss()
			a.handleError(w, r, http.StatusNotFound, err)
			return
		}

		hops := make([]int, len(forwardRoutes))
		for i, route := range forwardRoutes {
			hops[i] = len(route.Hops)
		}
		a.stats.found(hops)
		forwardPaths := make([][]routing.Hop, 0, len(forwardRoutes))
		for _, route := range forwardRoutes {
			forwardPaths = append(forwardPaths, route.Hops)
		}

		routes[edge] = forwardPaths
	}

	httputil.WriteJSON(w, r, http.StatusOK, routes)
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, HealthCheckResponse{
		ServiceName: "route-finder",
		BuildInfo:   info,
		StartedAt:   a.startedAt,
		DmsgAddr:    a.dmsgAddr,
		DmsgServers: a.DmsgServers.Load(),
	})
}

func (a *API) handleError(w http.ResponseWriter, r *http.Request, code int, e error) {
	if code != http.StatusNotFound {
		a.log(r).Warnf("%d: %s", code, e)
	}

	httputil.WriteJSON(w, r, code, rfclient.HTTPResponse{Error: &rfclient.HTTPError{Code: code, Message: e.Error()}})
}
