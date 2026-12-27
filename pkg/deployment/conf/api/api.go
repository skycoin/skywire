// Package api pkg/deployment/conf/api/api.go c3-net-discovery
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

// API represents the api of the stun-list service.
type API struct {
	http.Handler

	log *logging.Logger

	startedAt time.Time

	services *deployment.Services
	// servicesMu guards services.DmsgServers, which is refreshed in the
	// background from dmsg-discovery so the served bootstrap list reflects
	// the actual current addresses of each known dmsg-server PK rather
	// than the addresses baked into services-config.json at build time.
	servicesMu sync.RWMutex

	closeOnce sync.Once
	closeC    chan struct{}

	dmsgAddr string
}

// dmsgServersRefreshInterval is how often the bootstrap dmsg_servers list is
// refreshed from dmsg-discovery. 5m matches the dmsghttp endpoint cache.
const dmsgServersRefreshInterval = 5 * time.Minute

// maxBodyBytes caps a request body. No route reads one.
const maxBodyBytes = 64 << 10

// HealthCheckResponse is struct of /health endpoint
type HealthCheckResponse struct {
	ServiceName string          `json:"service_name,omitempty"`
	BuildInfo   *buildinfo.Info `json:"build_info,omitempty"`
	StartedAt   time.Time       `json:"started_at"`
	DmsgAddr    string          `json:"dmsg_address,omitempty"`
}

// Error is the object returned to the client when there's an error.
type Error struct {
	Error string `json:"error"`
}

// Config contains the list of stun servers and setup-nodes
type Config struct {
	StunServers       []string        `json:"stun_servers"`
	SetupNodes        []cipher.PubKey `json:"route_setup_nodes"`
	SurveyWhitelist   []cipher.PubKey `json:"survey_whitelist"`
	TransportSetupPKs []cipher.PubKey `json:"transport_setup"`
}

// New creates a new api. By default, serves the embedded deployment config
// (deployment.Prod). The domain parameter applies HTTP URL replacements for
// custom deployments; DMSG addresses are PK-based and don't change.
func New(log *logging.Logger, conf Config, domain, dmsgAddr string) *API {
	// Start from the full embedded deployment config (includes DMSG fields).
	// Deployment services are dmsg-only and addressed by public key (dmsg://<pk>),
	// which is domain-independent, so the legacy per-domain HTTP-URL rewrite is
	// gone; a custom deployment supplies its own services-config.json (SKYDEPLOY).
	_ = domain
	svcs := deployment.Prod

	// Override from config file if provided
	if conf.SetupNodes != nil {
		svcs.RouteSetupNodes = conf.SetupNodes
	}
	if conf.StunServers != nil {
		svcs.StunServers = conf.StunServers
	}
	if conf.SurveyWhitelist != nil {
		svcs.SurveyWhitelist = conf.SurveyWhitelist
	}
	if conf.TransportSetupPKs != nil {
		svcs.TransportSetupPKs = conf.TransportSetupPKs
	}

	api := &API{
		log:       log,
		startedAt: time.Now(),
		services:  &svcs,
		closeC:    make(chan struct{}),
		dmsgAddr:  dmsgAddr,
	}

	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)
	// Every route is a GET, so no handler reads a body. The cap only bounds what
	// a misbehaving client can make the server drain.
	r.Use(httputil.LimitBody(maxBodyBytes))
	// gzip JSON responses on the wire. This router is also served over dmsg,
	// where every byte is relayed.
	// gzip only bodies over CompressMinBytes: single entries and health lines are
	// smaller than the flate state that would compress them (httputil.CompressMin).
	r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
	r.Use(httputil.SetLoggerMiddleware(log))
	r.Get("/health", api.health)
	r.Get("/", api.config)
	r.Get("/dmsghttp", api.dmsghttp)

	api.Handler = r

	go api.refreshDmsgServersLoop()

	return api
}

// Close stops API.
func (a *API) Close() {
	a.closeOnce.Do(func() {
		close(a.closeC)
	})
}

// refreshDmsgServersLoop refreshes services.DmsgServers from dmsg-discovery
// at startup and then on a fixed interval. If dmsgd is unreachable or returns
// no entries, the previous in-memory list is kept (which on first attempt is
// the embedded list from services-config.json). This means the served
// bootstrap list converges on the live state without ever falling back to a
// stale-at-build-time response.
func (a *API) refreshDmsgServersLoop() {
	a.refreshDmsgServers()
	t := time.NewTicker(dmsgServersRefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-a.closeC:
			return
		case <-t.C:
			a.refreshDmsgServers()
		}
	}
}

func (a *API) refreshDmsgServers() {
	a.servicesMu.RLock()
	dmsgdURL := a.services.DmsgDiscovery
	a.servicesMu.RUnlock()
	if !strings.HasPrefix(dmsgdURL, "http://") && !strings.HasPrefix(dmsgdURL, "https://") { // only over plain HTTP
		return
	}
	live := fetchDMSGServers(dmsgdURL)
	if len(live) == 0 {
		// Either dmsgd unreachable or no servers registered — keep the
		// previous list (embedded on first call, last-known-good after).
		a.log.Debug("dmsg_servers refresh returned 0 entries; keeping previous list")
		return
	}
	entries := make([]deployment.DmsgServerEntry, 0, len(live))
	for _, s := range live {
		var e deployment.DmsgServerEntry
		e.Static = s.Static
		e.Server.Address = s.Server.Address
		entries = append(entries, e)
	}
	a.servicesMu.Lock()
	a.services.DmsgServers = entries
	a.servicesMu.Unlock()
	a.log.WithField("count", len(entries)).Debug("dmsg_servers refreshed from dmsg-discovery")
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, HealthCheckResponse{
		ServiceName: "config-bootstrapper",
		BuildInfo:   info,
		StartedAt:   a.startedAt,
		DmsgAddr:    a.dmsgAddr,
	})
}

func (a *API) config(w http.ResponseWriter, r *http.Request) {
	resp := a.Services()
	httputil.WriteJSON(w, r, http.StatusOK, &resp)
}

// Services returns a snapshot of the services config this API serves at
// GET /. It is taken under the lock so a caller encoding it doesn't see a
// torn state if refreshDmsgServers swaps the slice mid-encode.
func (a *API) Services() deployment.Services {
	a.servicesMu.RLock()
	defer a.servicesMu.RUnlock()
	return *a.services
}

func (a *API) dmsghttp(w http.ResponseWriter, r *http.Request) {
	httputil.WriteJSON(w, r, http.StatusOK, a.dmsghttpConfGen())
}

func (a *API) dmsghttpConfGen() httputil.DMSGHTTPConf {
	a.servicesMu.RLock()
	defer a.servicesMu.RUnlock()
	// Deployment services are dmsg-only: serve the dmsg:// service addresses
	// straight from the embedded config (services-config.json's *_dmsg fields).
	var dmsghttpConf httputil.DMSGHTTPConf
	for _, s := range a.services.DmsgServers {
		var e httputil.DMSGServersConf
		e.Static = s.Static
		e.Server.Address = s.Server.Address
		dmsghttpConf.DMSGServers = append(dmsghttpConf.DMSGServers, e)
	}
	dmsghttpConf.AddressResolver = a.services.AddressResolverDmsg
	dmsghttpConf.DMSGDiscovery = a.services.DmsgDiscoveryDmsg
	dmsghttpConf.RouteFinder = a.services.RouteFinderDmsg
	dmsghttpConf.ServiceDiscovery = a.services.ServiceDiscoveryDmsg
	dmsghttpConf.TranspordDiscovery = a.services.TransportDiscoveryDmsg
	return dmsghttpConf
}

func fetchDMSGServers(url string) []httputil.DMSGServersConf {
	var dmsgServersList []httputil.DMSGServersConf
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/dmsg-discovery/all_servers", url), nil)
	if err != nil {
		return dmsgServersList
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return dmsgServersList
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return dmsgServersList
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return dmsgServersList
	}
	err = json.Unmarshal(body, &dmsgServersList)
	if err != nil {
		return dmsgServersList
	}
	return dmsgServersList
}
