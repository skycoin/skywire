// Package api pkg/deployment/ar/api/api.go c3-net-discovery
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	kcp "github.com/0magnet/kcp-go/v5"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	armetrics "github.com/skycoin/skywire/pkg/deployment/ar/metrics"
	"github.com/skycoin/skywire/pkg/deployment/ar/store"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// ErrNotConnected is returned when requested peer is not connected.
var ErrNotConnected = errors.New("peer is not connected")

// ErrMissingNetworkType is returned when there is no type in request.
var ErrMissingNetworkType = errors.New("missing network type in request")

// WhitelistPKs holds the keys allowed to call the bulk deregistration endpoint.
var WhitelistPKs = httpauth.NewWhitelist()

// API represents the api of the address-resolver service.
type API struct {
	// Stats, when set, adds the process and traffic charts to the status page.
	Stats *charts.ServiceStats

	http.Handler

	log   *logging.Logger
	store store.Store

	metrics                     armetrics.Metrics
	reqsInFlightCountMiddleware *metricsutil.RequestsInFlightCountMiddleware

	udpConnsMu    sync.RWMutex
	udpConns      map[cipher.PubKey]net.Conn
	sudphSessions sudphSessions
	sudphLives    sync.Map // net.Conn -> *sudphSessionLife
	startedAt     time.Time

	closeOnce sync.Once
	closeC    chan struct{}

	dmsgAddr    string
	DmsgServers httputil.DmsgServerList

	// publicUDPAddr is the externally-reachable host:port of the AR's
	// SUDPH UDP listener. Empty when the operator hasn't configured one.
	// Visors that reach this AR over dmsghttp use the value advertised in
	// /health to dial SUDPH; without it those visors cannot register
	// SUDPH at all (no host part to UDP-resolve from a dmsg:// PK URL).
	publicUDPAddr string

	// dhtMirrorStcpr / dhtMirrorSudph mirror AR bind state to the DHT
	// under salts "addr:stcpr" / "addr:sudph". Each writes the same
	// addrresolver.VisorData payload that AR holds for that visor;
	// readers (visors / DHT full nodes) get the same view they would
	// from /resolve. Both are nil when the operator hasn't configured
	// a Redis mirror, in which case the bind handlers behave exactly
	// as before. Two mirrors instead of one keyed by (pk, transport)
	// avoids a merge-races on every Bind/DelBind: each transport type
	// owns its own DHT target.
	dhtMirrorStcpr dhtMirror
	dhtMirrorSudph dhtMirror

	// dialAssistFails aggregates the SUDPH reverse dial-assist requests that
	// are skipped because the peer has no live UDP connection — an expected
	// outcome that was logged once per attempt and, at ~9,475 lines/min on the
	// live deployment, drowned the address-resolver log. See dial_assist_log.go.
	dialAssistFails *dialAssistFailures

	// reach is what is known about whether each peer can actually be
	// transported, per type, published as the reach feed. See reach.go.
	reach *reachBook

	counters   arCounters
	chartsPage atomic.Pointer[charts.Page]

	// bindPub is the CXO bindings publisher, installed after the dmsg client
	// exists (see pkg/services/ar). Held atomically because the store writes
	// that notify it run on HTTP, UDP and CXO-ingest goroutines while the
	// service is already serving.
	bindPub atomic.Pointer[BindingsCXOPublisher]
}

// SetBindingsCXOPublisher installs (or clears, with nil) the publisher that
// mirrors this AR's bindings onto its CXO feed. Safe to call while serving.
func (a *API) SetBindingsCXOPublisher(p *BindingsCXOPublisher) {
	a.bindPub.Store(p)
}

// bindNotifyStore decorates the address store so that every successful write
// marks the affected (peer, transport type) dirty for the CXO bindings feed.
// A decorator rather than a call at each Bind / DelBind site: the eight sites
// are spread across the HTTP handlers, the SUDPH UDP loop and the CXO bind
// ingest, and a future ninth would silently miss the feed.
type bindNotifyStore struct {
	store.Store
	api *API
}

func (s *bindNotifyStore) Bind(ctx context.Context, netType types.Type, pk cipher.PubKey, visorData addrresolver.VisorData) error {
	err := s.Store.Bind(ctx, netType, pk, visorData)
	if err == nil {
		s.api.countBind(netType)
		s.api.reach.noteBind(netType, pk, visorData)
		s.api.bindPub.Load().MarkDirty(netType, pk)
	}
	return err
}

func (s *bindNotifyStore) DelBind(ctx context.Context, netType types.Type, pk cipher.PubKey) error {
	err := s.Store.DelBind(ctx, netType, pk)
	if err == nil {
		s.api.reach.noteDelBind(netType, pk)
		s.api.bindPub.Load().MarkDirty(netType, pk)
	}
	return err
}

// dhtMirror is the subset of dht.RedisMirror used by AR. Anything that
// can write a per-PK signed entry under a salt and tombstone it on
// deletion fits.
type dhtMirror interface {
	Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
	Delete(subjectPK cipher.PubKey)
}

// HealthCheckResponse is the /health body every service shares.
type HealthCheckResponse = httputil.HealthCheckResponse

// ArData has all the visors that have registered with sudph or stcpr transport
type ArData struct {
	Sudph []string `json:"sudph,omitempty"`
	Stcpr []string `json:"stcpr,omitempty"`
}

// Error is the object returned to the client when there's an error.
type Error struct {
	Error string `json:"error"`
}

// SetDHTMirrors wires per-transport DHT mirrors. Stcpr and sudph are
// independent — passing nil for either skips mirroring on that path.
// Should be called once at startup before the listeners are accepting
// traffic; concurrent calls are not supported.
func (a *API) SetDHTMirrors(stcpr, sudph dhtMirror) {
	a.dhtMirrorStcpr = stcpr
	a.dhtMirrorSudph = sudph
}

func (a *API) mirrorSTCPR(pk cipher.PubKey, data *addrresolver.VisorData) {
	if a.dhtMirrorStcpr == nil {
		return
	}
	a.dhtMirrorStcpr.Mirror(pk, data, uint64(time.Now().UnixNano())) //nolint:gosec
}

func (a *API) mirrorSUDPH(pk cipher.PubKey, data *addrresolver.VisorData) {
	if a.dhtMirrorSudph == nil {
		return
	}
	a.dhtMirrorSudph.Mirror(pk, data, uint64(time.Now().UnixNano())) //nolint:gosec
}

// BackfillDHTMirror walks AR's existing STCPR and SUDPH bindings and
// republishes each one through the configured mirrors so the DHT view
// converges on whatever AR's redis store already holds, rather than
// only ever reflecting binds that arrive after startup.
//
// Best-effort: a single Resolve failure logs and skips that PK; a
// GetAll failure logs and skips that whole transport type. We do not
// abort startup — AR continues serving HTTP either way, and live
// Bind/DelBind traffic will gradually rebuild the mirror anyway.
func (a *API) BackfillDHTMirror(ctx context.Context, log logging.FieldLogger) {
	if a.dhtMirrorStcpr == nil && a.dhtMirrorSudph == nil {
		return
	}
	totals := map[types.Type]int{}
	for _, netType := range []types.Type{types.STCPR, types.SUDPH} {
		var mirror dhtMirror
		switch netType {
		case types.STCPR:
			mirror = a.dhtMirrorStcpr
		case types.SUDPH:
			mirror = a.dhtMirrorSudph
		}
		if mirror == nil {
			continue
		}
		pkStrs, err := a.store.GetAll(ctx, netType)
		if err != nil {
			log.WithError(err).WithField("type", netType).Warn("DHT backfill: GetAll failed")
			continue
		}
		for _, pkStr := range pkStrs {
			if ctx.Err() != nil {
				return
			}
			var pk cipher.PubKey
			if err := pk.Set(pkStr); err != nil {
				continue
			}
			data, err := a.store.Resolve(ctx, netType, pk)
			if err != nil {
				continue
			}
			mirror.Mirror(pk, &data, uint64(time.Now().UnixNano())) //nolint:gosec
			totals[netType]++
		}
	}
	log.WithField("stcpr", totals[types.STCPR]).
		WithField("sudph", totals[types.SUDPH]).
		Info("DHT backfill complete")
}

// maxBodyBytes caps a request body. Every legitimate body here is under
// 100 KiB, the largest a key list of all ~1150 visors (2026-10-05).
const maxBodyBytes = 1 << 20

// New creates a new api. publicUDPAddr is the externally-reachable
// host:port of the AR's SUDPH UDP listener (e.g. "ar.example.com:30178");
// pass empty when not configured — clients that reach the AR over
// dmsghttp will then have no way to register SUDPH.
func New(log *logging.Logger, s store.Store, nonceStore httpauth.NonceStore,
	enableMetrics bool, m armetrics.Metrics, dmsgAddr, publicUDPAddr string) *API {
	api := &API{
		log:                         log,
		metrics:                     m,
		reqsInFlightCountMiddleware: metricsutil.NewRequestsInFlightCountMiddleware(),
		udpConns:                    make(map[cipher.PubKey]net.Conn),
		startedAt:                   time.Now(),
		closeC:                      make(chan struct{}),
		dmsgAddr:                    dmsgAddr,
		publicUDPAddr:               publicUDPAddr,
		dialAssistFails:             newDialAssistFailures(dialAssistSummaryInterval),
		reach:                       newReachBook(log),
	}
	// Every store write goes through the notifier so the CXO bindings feed
	// (pkg/deployment/ar/api/cxo_publisher.go) learns about it from ONE place
	// rather than from each of the eight Bind / DelBind call sites — the HTTP
	// handlers, the SUDPH UDP loop and the CXO bind ingest. The notifier is
	// inert until SetBindingsCXOPublisher installs a publisher.
	api.store = &bindNotifyStore{Store: s, api: api}

	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)
	r.Use(httputil.LimitBody(maxBodyBytes))
	// No blanket response compression: the per-visor resolve and bind answers
	// are under 100 bytes, and chi's Compress kept ~130 pooled flate writers
	// (~110 MB) live under a 256 MiB GOMEMLIMIT — the AR spent two thirds of
	// its CPU in GC (2026-09-10). Only the bulk /transports listing is worth it.
	if enableMetrics {
		r.Use(api.reqsInFlightCountMiddleware.Handle)
		r.Use(metricsutil.RequestDurationMiddleware)
	}
	r.Use(httputil.SetLoggerMiddleware(log))

	r.Group(func(r *httputil.Router) {
		r.Use(httpauth.MakeMiddleware(nonceStore))

		r.Post("/bind/stcpr", api.bind)
		r.Delete("/bind/stcpr", api.delBind)
		r.Post("/bind/quic", api.bindQUIC)
		r.Post("/bind/wt", api.bindWT)
		r.Get("/resolve/{type}/{pk}", api.resolve)
	})

	r.Get("/health", api.health)
	r.Get("/sudph-sessions", api.sudphSessionsHandler)
	r.Get("/", api.ChartsPage)
	r.With(httputil.CompressMin(httputil.CompressMinBytes, 5)).Get("/transports", api.transports)
	r.Delete("/deregister/{network}", api.deregister)

	nonceHandler := &httpauth.NonceHandler{Store: nonceStore}
	r.Get("/security/nonces/{pk}", nonceHandler.ServeHTTP)

	api.Handler = r

	go api.updateMetricsLoop()

	return api
}

// Close stops API.
func (a *API) Close() {
	a.closeOnce.Do(func() {
		close(a.closeC)
		a.reach.close()
	})
}

func (a *API) updateMetricsLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	a.updateMetrics()
	for {
		select {
		case <-a.closeC:
			return
		case <-ticker.C:
			a.updateMetrics()
		}
	}
}

func (a *API) updateMetrics() {
	a.udpConnsMu.RLock()
	clientsCount := len(a.udpConns)
	a.udpConnsMu.RUnlock()

	a.metrics.SetClientsCount(int64(clientsCount))
}

func (a *API) logger(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

// isPublicIPv6 reports whether an IP is a globally-routable IPv6
// address. netutil.IsPublicIP is v4-only (any v6 input falls through
// to the final "return false"), so #1525 Phase 2c needs its own
// validator for declared PublicIPv6 fields. Rejects loopback, link-
// local (uni/multi), and ULA (fc00::/7 via net.IP.IsPrivate); accepts
// every other v6 address. Documentation ranges (2001:db8::/32) are
// intentionally NOT rejected here — Go's stdlib doesn't have a flag
// for them; operators using documentation addresses in real configs
// is a config bug not worth specially handling. Returns false for
// nil and for v4 inputs (caller is expected to gate on family).
func isPublicIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip.IsUnspecified() { // "::" — the v6 all-zeros sentinel, not routable
		return false
	}
	if ip.IsPrivate() { // fc00::/7 (ULA)
		return false
	}
	return true
}

// splitFamilyAddr returns the IPv4 and IPv6 RemoteAddr values for an
// observed bind source address. Exactly one of the return values is
// non-empty; family is inferred by parsing the host portion of addr.
// addr may be either a bare host ("1.2.3.4" / "::1" — STCPR style)
// or host:port ("1.2.3.4:5060" / "[::1]:5060" — SUDPH style); both
// are accepted. An unparseable input (host that isn't a valid IP)
// falls through to v4 to match historical behavior where any
// non-empty observed RemoteAddr went into the single RemoteAddr
// field unchanged.
//
// Paired with the per-family merge in store.Bind: a dual-stack
// visor's two binds (one over IPv4 HTTP, one over IPv6 HTTP) each
// populate one of v4/v6 here, and the store merges them into a
// single record. See pkg/transport/network/addrresolver.VisorData
// and #1525 for the full design.
func splitFamilyAddr(addr string) (v4, v6 string) {
	if addr == "" {
		return "", ""
	}
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() != nil {
		return addr, ""
	}
	return "", addr
}

func (a *API) bind(w http.ResponseWriter, r *http.Request) {
	a.bindForType(w, r, types.STCPR)
}

// bindQUIC handles POST /bind/quic — registers the visor's QUIC UDP address
// (#2607 QUIC follow-on). Same validation as STCPR; stored under the QUIC type
// for peers to Resolve.
// bindWT handles POST /bind/wt — registers the visor's WebTransport UDP address
// AND its self-signed cert hash (carried in the bind payload's CertHash, stored
// via VisorData's embedded LocalAddresses so /resolve/wt returns it). Same
// validation as STCPR/QUIC; stored under the WT type.
func (a *API) bindWT(w http.ResponseWriter, r *http.Request) {
	a.bindForType(w, r, types.WT)
}

func (a *API) bindQUIC(w http.ResponseWriter, r *http.Request) {
	a.bindForType(w, r, types.QUIC)
}

// bindForType is the shared body for the address-registration handlers. The
// transport type selects the store bucket peers Resolve against; STCPR
// additionally mirrors to the secondary (v6) AR.
func (a *API) bindForType(w http.ResponseWriter, r *http.Request, tpType types.Type) {
	a.counters.add(chartBindHTTP + typeName(string(tpType)))
	remoteAddr := httpauth.GetRemoteAddr(r)
	a.logger(r).Debugf("New POST /bind/%s request from %v", tpType, remoteAddr)

	ctx := r.Context()

	pk, ok := r.Context().Value(httpauth.ContextAuthKey).(cipher.PubKey)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		a.logger(r).WithError(err).Errorf("Failed to read /bind/%s request body", tpType)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	var localAddresses addrresolver.LocalAddresses
	if err := json.Unmarshal(rawBody, &localAddresses); err != nil {
		a.logger(r).WithError(err).Errorf("Failed to unmarshal data: %v", string(rawBody))
		httputil.WriteJSON(w, r, http.StatusBadRequest, &Error{Error: "cannot read the addresses"})
		return
	}

	if !netutil.IsPublicIP(net.ParseIP(remoteAddr)) {
		// Observed source IP is non-public — typically because the visor
		// shares a host with AR and reaches it via hairpin SNAT through
		// a Docker bridge (e.g., 172.x.y.z) rather than its real public
		// IP. If the visor declared a known-public PublicIP in the bind
		// payload, trust that instead; rejecting the bind would lose all
		// AR coverage for that visor's transport. Visors that don't declare
		// (older clients, or genuinely-misconfigured proxy/IPv6 traffic)
		// still hit the original reject below.
		if localAddresses.PublicIP != "" && netutil.IsPublicIP(net.ParseIP(localAddresses.PublicIP)) {
			a.logger(r).Infof("%s: observed %v non-public; using declared PublicIP %v for %v",
				tpType, remoteAddr, localAddresses.PublicIP, pk)
			remoteAddr = localAddresses.PublicIP
		} else {
			err := fmt.Sprintf("Cannot bind %v to %v (%s). Invalid IP address in request: %v", pk, remoteAddr, tpType, localAddresses)
			a.logger(r).Errorf("%s", err)
			httputil.WriteJSON(w, r, http.StatusBadRequest, &Error{
				Error: err,
			})
			return
		}
	}

	if !a.bindDialable(tpType, pk, remoteAddr, localAddresses) {
		// Not declared as accepting the type and not naming the address: the
		// visor is probably behind NAT and peers could not dial it here.
		err := fmt.Sprintf("Cannot bind %v to %v (%s). Remote address not present in request: %v", pk, remoteAddr, tpType, localAddresses)
		a.logger(r).Errorf("%s", err)

		httputil.WriteJSON(w, r, http.StatusBadRequest, &Error{
			Error: err,
		})
		return
	}

	v4Addr, v6Addr := splitFamilyAddr(remoteAddr)
	// #1525 Phase 2c: when the visor declares an IPv6 public address in
	// LocalAddresses.PublicIPv6, populate RemoteAddrV6 from it. This is
	// the critical path for dmsg-routed AR (the production default): the
	// observed remoteAddr is the dmsg-bridge's source, NOT the visor's
	// own family — so splitFamilyAddr on the observed source gives the
	// dmsg-bridge's family, not the visor's. The declared PublicIPv6
	// fills the gap so dual-stack visors over dmsg can register both
	// families. We validate the declared value as a public IPv6 to
	// avoid honoring spoofed/loopback declarations.
	if localAddresses.PublicIPv6 != "" {
		if isPublicIPv6(net.ParseIP(localAddresses.PublicIPv6)) {
			v6Addr = localAddresses.PublicIPv6
		} else {
			a.logger(r).Debugf("%s: ignoring declared PublicIPv6 %q (not a public IPv6)", tpType, localAddresses.PublicIPv6)
		}
	}
	visorData := addrresolver.VisorData{
		RemoteAddr:     v4Addr,
		RemoteAddrV6:   v6Addr,
		LocalAddresses: localAddresses,
	}

	if err := a.store.Bind(ctx, tpType, pk, visorData); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		a.logger(r).Errorf("Failed to bind PK (%s): %v", tpType, err)

		return
	}

	if tpType == types.STCPR {
		a.mirrorSTCPR(pk, &visorData)
	}

	w.WriteHeader(http.StatusOK)
	a.logger(r).Debugf("Bound %v to %v (%s)", pk, remoteAddr, tpType)
}

func (a *API) delBind(w http.ResponseWriter, r *http.Request) {
	remoteAddr := httpauth.GetRemoteAddr(r)

	a.logger(r).Debugf("New DELETE /bind/stcpr request from %v", remoteAddr)

	ctx := r.Context()

	pk, ok := r.Context().Value(httpauth.ContextAuthKey).(cipher.PubKey)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if err := a.store.DelBind(ctx, types.STCPR, pk); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		a.logger(r).Errorf("Failed to delete bind PK (STCPR): %v", err)

		return
	}

	if a.dhtMirrorStcpr != nil {
		a.dhtMirrorStcpr.Delete(pk)
	}

	w.WriteHeader(http.StatusOK)
	a.logger(r).Debugf("Deleted bind %v from %v (STCPR)", pk, remoteAddr)
}

// bindDialable decides whether peers can dial the visor at remoteAddr, the
// address the AR sees it at, for type t. A fresh reach declaration that
// accepts t settles it. Otherwise the visor must name remoteAddr in its bind,
// which a visor behind NAT passes by appending its public IP. A declaration
// that leaves t out does not refuse the bind: a visor publishes its first one
// before all its transport clients are up.
func (a *API) bindDialable(t types.Type, pk cipher.PubKey, remoteAddr string, local addrresolver.LocalAddresses) bool {
	if name, known := bookTypeName[types.NormalizeType(t)]; known {
		if acc, ok := a.reach.declAccepts(pk, time.Now()); ok && slices.Contains(acc, name) {
			return true
		}
	}
	return a.hasAddress(remoteAddr, local)
}

// Check if localAddresses contains given address
// Address provided must be in host:port form while addresses
// in the local are plain IP addresses
func (a *API) hasAddress(ip string, local addrresolver.LocalAddresses) bool {
	return slices.Contains(local.Addresses, ip)
}

func (a *API) resolve(w http.ResponseWriter, r *http.Request) {

	remoteAddr := httpauth.GetRemoteAddr(r)

	a.logger(r).Debugf("New /resolve request from %v", remoteAddr)

	tpType := r.PathValue("type")
	rawReceiverPK := r.PathValue("pk")
	a.logger(r).Debugf("New /resolve request of type %v from %v", tpType, remoteAddr)

	ctx := r.Context()

	senderPK, ok := ctx.Value(httpauth.ContextAuthKey).(cipher.PubKey)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	receiverPK := cipher.PubKey{}
	if err := receiverPK.UnmarshalText([]byte(rawReceiverPK)); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	receiverVisorData, err := a.store.Resolve(ctx, types.Type(tpType), receiverPK)
	// ErrNoEntry: no record for this PK. ErrUnknownTransportType: a type the AR
	// doesn't resolve at all (e.g. webrtc, which dials by PK over dmsg signaling
	// and has no AR record) — the redis store reports this where the mem store
	// reports ErrNoEntry. Both mean "nothing to resolve here" and must be 404,
	// not a 500 server-fault (the AR-500 regression this endpoint has hit before).
	if errors.Is(err, store.ErrNoEntry) || errors.Is(err, store.ErrUnknownTransportType) {
		a.countResolve(tpType, resolveNotFound)
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// Any other store error is the store being unavailable, e.g. redis loading
	// its dataset after a restart. 503 tells the client to retry shortly.
	if err != nil {
		a.logger(r).Errorf("Failed to resolve PK:%v (%v): %v", receiverPK, tpType, err)
		w.Header().Set("Retry-After", "2")
		httputil.WriteJSON(w, r, http.StatusServiceUnavailable, &Error{Error: "address store unavailable"})
		return
	}

	if sameIP(receiverVisorData.RemoteAddr, remoteAddr) {
		a.logger(r).Debugf("Visors have the same remote address: %v, %v", receiverVisorData.RemoteAddr, remoteAddr)
		receiverVisorData.Local = true
	} else {
		a.logger(r).Debugf("Visors have different remote addresses: %v, %v", receiverVisorData.RemoteAddr, remoteAddr)
	}

	a.countResolve(tpType, resolveFound)
	// Sender gets the receiver's data and dails to it.
	httputil.WriteJSON(w, r, http.StatusOK, receiverVisorData)
	a.logger(r).Debugf("Resolved %v to %v (%v)", receiverPK, receiverVisorData, tpType)

	if types.Type(tpType) == types.SUDPH {

		// The sender already has its 200, so a sender without a record only
		// skips the dial-assist.
		senderVisorData, err := a.store.Resolve(ctx, types.Type(tpType), senderPK)
		if err != nil {
			a.logger(r).Debugf("No dial-assist for %v: sender %v has no %v record: %v", receiverPK, senderPK, tpType, err)
			return
		}

		// The receiver is also asked to dail to the sender in (SUDPH).
		if err := a.askToDialUDP(receiverPK, senderPK, r, senderVisorData); err != nil {
			// "peer is not connected" means the receiver has an AR record but
			// no live UDP control connection right now — it is offline, or the
			// record is stale. The sender already has its 200 and will still
			// dial; only the simultaneous-open nudge is skipped. That is an
			// expected outcome, not a fault, and one WARN per attempt made it
			// ~9,475 lines/min in production. Count it and report the rate
			// once per window instead; the individual event stays at Debug.
			if errors.Is(err, ErrNotConnected) {
				a.logger(r).Debugf("Failed to ask %v to dial %v@%v: %v", receiverPK, senderPK, remoteAddr, err)
				if s := a.dialAssistFails.record(time.Now(), receiverPK); s != nil {
					a.log.WithField("window", s.Window.Round(time.Second).String()).
						WithField("skipped", s.Count).
						WithField("peers", s.Peers).
						WithField("top_peers", s.TopPeers).
						Info("SUDPH dial-assist requests skipped: peer is not connected")
				}
				return
			}
			a.logger(r).Warnf("Failed to ask %v to dial %v@%v: %v", receiverPK, senderPK, remoteAddr, err)
			return
		}

		a.logger(r).Debugf("Asked %v to dial %v (%v)", receiverPK, senderPK, tpType)
	}
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, HealthCheckResponse{
		ServiceName: "address-resolver",
		BuildInfo:   info,
		StartedAt:   a.startedAt,
		DmsgAddr:    a.dmsgAddr,
		DmsgServers: a.DmsgServers.Load(),
		UDPAddr:     a.publicUDPAddr,
	})
}

func (a *API) transports(w http.ResponseWriter, r *http.Request) {
	a.counters.add(chartListRequests)

	info := &ArData{
		Sudph: a.getTransports(r, types.SUDPH),
		Stcpr: a.getTransports(r, types.STCPR),
	}

	httputil.WriteJSON(w, r, http.StatusOK, info)
}

func (a *API) deregister(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a.log.Info("Deregistration process started.")

	if _, status, err := WhitelistPKs.Authorize(r); err != nil {
		a.log.WithError(err).Error("Deregistration process interrupt.")
		w.WriteHeader(status)
		return
	}

	var netType types.Type
	switch r.PathValue("network") {
	case "sudph":
		netType = types.SUDPH
	case "stcpr":
		netType = types.STCPR
	default:
		a.log.WithError(ErrMissingNetworkType).WithField("Step", "Checking Network Type").Error("Deregistration process interrupt.")
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	pks, err := httpauth.ReadKeyList(r)
	if err != nil {
		a.log.WithError(err).Error("Deregistration process interrupt.")
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	for _, pk := range pks {
		err := a.store.DelBind(ctx, netType, pk)
		if err != nil {
			a.log.WithFields(logging.Fields{"PK": pk.Hex(), "Step": "Delete Bind"}).Error("Deregistration process interrupt.")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch netType {
		case types.STCPR:
			if a.dhtMirrorStcpr != nil {
				a.dhtMirrorStcpr.Delete(pk)
			}
		case types.SUDPH:
			if a.dhtMirrorSudph != nil {
				a.dhtMirrorSudph.Delete(pk)
			}
		}
	}

	a.log.WithFields(logging.Fields{"Number of Keys": len(pks), "Keys": pks, "Network Type": netType}).Info("Deregistration process completed.")
	httputil.WriteJSON(w, r, http.StatusOK, nil)
}

func (a *API) getTransports(r *http.Request, netType types.Type) []string {
	ctx := r.Context()
	pks, err := a.store.GetAll(ctx, netType)
	if err != nil {
		a.logger(r).Warnf("Failed to get all (%v) transports", netType)
		return nil
	}
	return pks
}

func (a *API) askToDialUDP(dialerPK, dialeePK cipher.PubKey, r *http.Request, dialeeVisorData addrresolver.VisorData) error {
	a.logger(r).Debugf("Sending %v@%v to %v", dialeePK, dialeeVisorData.RemoteAddr, dialerPK)
	return a.sendDialRequest(dialerPK, dialeePK, dialeeVisorData)
}

// sendDialRequest asks dialerPK, over its control connection, to dial
// dialeePK, which is the simultaneous open a sudph transport needs.
func (a *API) sendDialRequest(dialerPK, dialeePK cipher.PubKey, dialeeVisorData addrresolver.VisorData) error {
	conn, ok := a.udpConn(dialerPK)
	if !ok {
		return ErrNotConnected
	}

	remote := addrresolver.RemoteVisor{
		PK:   dialeePK,
		Addr: dialeeVisorData.RemoteAddr,
	}

	data, err := json.Marshal(remote)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	if err := writeSUDPH(conn, data); err != nil {
		return err
	}

	return nil
}

func (a *API) udpConn(pk cipher.PubKey) (net.Conn, bool) {
	a.udpConnsMu.RLock()
	defer a.udpConnsMu.RUnlock()

	conn, ok := a.udpConns[pk]

	return conn, ok
}

func (a *API) setUDPConn(pk cipher.PubKey, conn net.Conn) {
	a.udpConnsMu.Lock()
	defer a.udpConnsMu.Unlock()

	a.udpConns[pk] = conn
	a.reach.setLive(pk, true)
}

func (a *API) deleteUDPConn(pk cipher.PubKey) {
	a.udpConnsMu.Lock()
	defer a.udpConnsMu.Unlock()

	delete(a.udpConns, pk)
	a.reach.setLive(pk, false)
}

// sudphHandshakeTimeout is the per-connection deadline for completing the
// SUDPH responder handshake. Legitimate clients on a healthy network
// complete the 3-frame exchange in well under a second, but real visors
// on slow / lossy links (high RTT + KCP retransmission) can take longer.
// The default handshake.Timeout of 10s was needlessly generous for a
// public-facing UDP listener and let scanner / broken-client connections
// accumulate state for the full 10s; 3s was tight enough that legitimate
// slow clients were timing out and never appearing in the AR. 5s is the
// compromise: still shaves ~50% off the worst-case scanner waste vs. the
// 10s default, while leaving enough budget for high-RTT real handshakes.
const sudphHandshakeTimeout = 5 * time.Second

// sudphMaxInFlightHandshakes caps the number of concurrent in-flight
// SUDPH handshakes. Any new UDP connection arriving while this many
// handshakes are already in progress is immediately closed rather than
// queued, providing hard backpressure against scanner floods. In
// steady state a healthy AR sees ~10 concurrent handshakes, so 256 is
// ~25× headroom for legitimate bursts while still bounding resource
// usage.
const sudphMaxInFlightHandshakes = 256

// sudphMaxRegistering caps the peers that finished the handshake but have not sent their
// addresses. They hold no handshake slot, so silent ones do not keep others out.
const sudphMaxRegistering = 4096

// sudphAcceptRetry is the pause after a failed accept.
const sudphAcceptRetry = time.Second

// ListenUDP listens for UDP connections for SUDPH.
func (a *API) ListenUDP(listener net.Listener) {
	if kl, ok := listener.(*kcp.Listener); ok {
		a.sudphSessions.lis.Store(kl)
	}
	a.log.Infof("Listening UDP on %v", listener.Addr())

	// Semaphore bounding in-flight handshake goroutines.
	sem := make(chan struct{}, sudphMaxInFlightHandshakes)
	registering := make(chan struct{}, sudphMaxRegistering)

	for {
		conn, err := listener.Accept()
		if err != nil {
			// Accept errors on a KCP listener can occur under load
			// (EMFILE, invalid peer packets). Previously this was a
			// Fatal that killed the whole AR process; continue the
			// loop instead so transient errors don't take the
			// service down.
			a.log.WithError(err).Warn("SUDPH listener Accept error, continuing")
			select {
			case <-a.closeC:
				return
			case <-time.After(sudphAcceptRetry): // a broken socket fails at once each time
			}
			continue
		}

		conn = a.sudphSessions.track(conn)

		// Non-blocking acquire: if the semaphore is full, drop
		// the connection immediately rather than queueing.
		select {
		case sem <- struct{}{}:
		default:
			a.log.Warnf("SUDPH handshake queue full (%d in flight), dropping %s",
				sudphMaxInFlightHandshakes, conn.RemoteAddr())
			if closeErr := conn.Close(); closeErr != nil {
				a.log.WithError(closeErr).Debug("Failed to close dropped SUDPH connection")
			}
			continue
		}

		// Per-connection and below debug: every visor in the network
		// re-dials this listener, and the interesting line is the "Bound
		// ... (SUDPH)" that follows a successful handshake, not the accept.
		if logging.TraceEnabled() {
			logging.Trace(a.log, fmt.Sprintf("Accepted new UDP connection from %q", conn.RemoteAddr()))
		}

		go func(c net.Conn) {
			bind := a.sudphConnHandshake(c)
			<-sem
			if bind == nil {
				return
			}
			select {
			case registering <- struct{}{}:
				defer func() { <-registering }()
				bind()
			default:
				a.log.Warnf("%d SUDPH peers have not sent their addresses yet, dropping %s", sudphMaxRegistering, c.RemoteAddr())
				c.Close() //nolint:errcheck,gosec
			}
		}(conn)
	}
}

// sudphConnHandshake returns the registration that follows, nil when the handshake failed.
func (a *API) sudphConnHandshake(conn net.Conn) (bind func()) {
	remoteAddr := conn.RemoteAddr().String()

	hs := handshake.ResponderHandshake(func(_ handshake.Frame2) error { return nil })

	wrapped, err := network.DoHandshakeWithTimeout(conn, hs, types.SUDPH, sudphHandshakeTimeout, a.log)
	if err != nil {
		// Close the connection on handshake failure to prevent KCP session goroutine leak.
		if closeErr := conn.Close(); closeErr != nil {
			a.log.WithError(closeErr).Debug("Failed to close connection after handshake failure")
		}
		return nil
	}

	remote := wrapped.RemoteAddr().(dmsg.Addr)

	a.log.Infof("Performed handshake via UDP with %v@%v", remote, conn.RemoteAddr())

	return func() { a.bindSUDPH(wrapped, remoteAddr, remote.PK.String()) }
}

// sudphReadTimeout is the maximum time to wait for data from a SUDPH connection.
// Clients send heartbeats every 10s and re-register every 90s, so 3 minutes
// is generous enough to detect dead connections without false positives.
const sudphReadTimeout = 3 * time.Minute

// sudphWriteTimeout bounds a write to a SUDPH session. A peer that stops
// acking fills the KCP send window, and without it every lookup that
// asks that peer to dial blocks forever and pins its own session.
var sudphWriteTimeout = 10 * time.Second

func writeSUDPH(conn net.Conn, b []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(sudphWriteTimeout)); err != nil {
		return err
	}
	_, err := conn.Write(b)
	return err
}

// sudphInitialReadTimeout is the maximum time to wait for the initial
// LocalAddresses payload after a successful handshake.
const sudphInitialReadTimeout = 30 * time.Second

// effectiveSUDPHAddr returns the address to register for a SUDPH visor.
// Normally that's the observed UDP source, but when the observed source is
// non-public AND the visor declared a public PublicIP+Port, the declared
// address is used instead. This is the hairpin-SNAT case: a visor on the
// same Docker host as the AR reaches the AR's UDP socket via the docker
// bridge, so the observed source IP is the bridge gateway (172.16-31.x.y) —
// unreachable from external peers. The visor's declared listen port
// (LocalAddresses.Port) is the externally-reachable port. Must be applied on
// BOTH the initial bind and every re-registration, otherwise the 90s
// re-register overwrites a correct initial bind with the bridge address.
func (a *API) effectiveSUDPHAddr(observed string, la addrresolver.LocalAddresses, pk cipher.PubKey) string {
	host, _, err := net.SplitHostPort(observed)
	if err != nil || netutil.IsPublicIP(net.ParseIP(host)) {
		return observed
	}
	if la.PublicIP != "" && la.Port != "" && netutil.IsPublicIP(net.ParseIP(la.PublicIP)) {
		declared := net.JoinHostPort(la.PublicIP, la.Port)
		a.log.Infof("SUDPH: observed %v non-public; using declared %v for %v", observed, declared, pk)
		return declared
	}
	return observed
}

func (a *API) bindSUDPH(conn net.Conn, remoteAddr, strPK string) {
	a.counters.add(chartBindUDP)
	a.log.Infof("Binding %v to %v (SUDPH)", strPK, remoteAddr)

	var pk cipher.PubKey
	if err := pk.Set(strPK); err != nil {
		a.log.WithError(err).Errorf("Failed to parse (SUDPH) PK %q", strPK)
		return
	}

	oldConn, ok := a.udpConn(pk)
	if !ok {
		oldConn = nil
	}
	a.sudphSessionStart(conn, oldConn, remoteAddr)
	if ok {
		a.log.Infof("New connection from %v, closing old one", pk)
		// Remove the old connection from the map BEFORE closing it.
		// This prevents the old goroutine's deferred cleanupUDPConn from
		// deleting the NEW connection that we're about to store.
		a.deleteUDPConn(pk)
		if err := oldConn.Close(); err != nil {
			a.log.WithError(err).Warnf("Failed to close old connection")
		}
	}

	a.setUDPConn(pk, conn)

	buf := make([]byte, 4096)

	if err := conn.SetReadDeadline(time.Now().Add(sudphInitialReadTimeout)); err != nil {
		a.log.WithError(err).Warnf("Failed to set read deadline")
		a.sudphSessionEnd(conn, sudphEndReadError)
		a.cleanupUDPConn(pk, conn)
		return
	}

	n, err := conn.Read(buf)
	if err != nil {
		a.log.WithError(err).Warnf("Failed to read from connection")
		a.sudphSessionEnd(conn, sudphReadEndReason(err))
		a.cleanupUDPConn(pk, conn)
		return
	}

	var localAddresses addrresolver.LocalAddresses
	if err := json.Unmarshal(buf[:n], &localAddresses); err != nil {
		a.log.WithError(err).Warnf("Failed to unmarshal data: %v", string(buf[:n]))
		a.sudphSessionEnd(conn, sudphEndBadRegister)
		a.cleanupUDPConn(pk, conn)
		return
	}

	v4SUDPH, v6SUDPH := splitFamilyAddr(a.effectiveSUDPHAddr(remoteAddr, localAddresses, pk))
	visorData := addrresolver.VisorData{
		RemoteAddr:     v4SUDPH,
		RemoteAddrV6:   v6SUDPH,
		LocalAddresses: localAddresses,
	}

	bindCtx, bindCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer bindCancel()
	if err := a.store.Bind(bindCtx, types.SUDPH, pk, visorData); err != nil {
		a.log.WithError(err).Errorf("Failed to bind (SUDPH) pk %q to addr %q", strPK, remoteAddr)
		a.sudphSessionEnd(conn, sudphEndBindFailed)
		a.cleanupUDPConn(pk, conn)
		return
	}

	a.mirrorSUDPH(pk, &visorData)

	a.log.Infof("Bound %v to %v (SUDPH)", pk, remoteAddr)

	go func(pk cipher.PubKey, fromAddr string, conn net.Conn) {
		end := sudphEndReadError
		defer func() {
			a.sudphSessionEnd(conn, end)
			a.cleanupUDPConn(pk, conn)
		}()

		// Last address this peer was bound to, so a routine re-register
		// (once a minute per visor, address unchanged) stays at trace and
		// only an actual move is worth debug.
		boundV4, boundV6 := visorData.RemoteAddr, visorData.RemoteAddrV6

		for {
			if err := conn.SetReadDeadline(time.Now().Add(sudphReadTimeout)); err != nil {
				a.log.Warnf("Failed to set read deadline for %v: %v", pk, err)
				return
			}

			buf := make([]byte, 4096)

			n, err := conn.Read(buf)
			if err != nil {
				a.log.Warnf("Failed to read packet from %v: %v", pk, err)
				end = sudphReadEndReason(err)
				return
			}
			handled := time.Now()

			data := buf[:n]
			logSUDPHPacket(a.log, pk, fromAddr, data)
			if string(data) == addrresolver.UDPKeepHeartbeatMessage {
				// Echo heartbeats so the visor can detect a dead AR
				// connection. Over KCP-on-UDP a visor's writes keep
				// "succeeding" even after this AR process is gone (e.g. a
				// redeploy), so without an inbound signal the visor never
				// notices, never reconnects, and its SUDPH entry goes
				// stale. The echo gives the visor read loop a liveness
				// deadline to trip. Best-effort.
				err := writeSUDPH(conn, data)
				a.sudphCountStall("heartbeat echo", time.Since(handled))
				if err != nil {
					a.log.Debugf("Failed to echo SUDPH heartbeat to %v: %v", pk, err)
					end = sudphEndEchoFailed
					return
				}
				continue
			}
			if string(data) == addrresolver.UDPDelBindMessage {
				end = sudphEndDelBind
				err = a.store.DelBind(context.Background(), types.SUDPH, pk)
				if err != nil {
					a.log.Warnf("Failed to delete bind (SUDPH) in redis %v: %v", pk, err)
					return
				}
				if a.dhtMirrorSudph != nil {
					a.dhtMirrorSudph.Delete(pk)
				}
				a.log.Debugf("Deleted bind %v from %v (SUDPH)", pk, remoteAddr)
				return
			}
			if req, ok := addrresolver.ParseUDPResolveRequest(data); ok {
				err := a.resolveOverUDP(conn, pk, req)
				a.sudphCountStall("lookup", time.Since(handled))
				if err != nil {
					a.log.Debugf("Failed to answer a UDP lookup from %v: %v", pk, err)
					end = sudphEndLookupFailed
					return
				}
				continue
			}
			// Handle re-registration: try to unmarshal as LocalAddresses
			var localAddresses addrresolver.LocalAddresses
			if err := json.Unmarshal(data, &localAddresses); err == nil && localAddresses.Port != "" {
				// Apply the same hairpin-SNAT override as the initial bind,
				// otherwise this re-register overwrites a correct initial
				// bind with the docker-bridge source address.
				v4Re, v6Re := splitFamilyAddr(a.effectiveSUDPHAddr(fromAddr, localAddresses, pk))
				newVisorData := addrresolver.VisorData{
					RemoteAddr:     v4Re,
					RemoteAddrV6:   v6Re,
					LocalAddresses: localAddresses,
				}
				err := a.store.Bind(context.Background(), types.SUDPH, pk, newVisorData)
				a.sudphCountStall("re-register", time.Since(handled))
				if err != nil {
					a.log.Warnf("Failed to re-bind (SUDPH) for %v: %v", pk, err)
				} else {
					a.mirrorSUDPH(pk, &newVisorData)
					if v4Re != boundV4 || v6Re != boundV6 {
						a.log.Debugf("Re-bound %v to %v/%v (SUDPH, was %v/%v)", pk, v4Re, v6Re, boundV4, boundV6)
						boundV4, boundV6 = v4Re, v6Re
					} else if logging.TraceEnabled() {
						logging.Trace(a.log, fmt.Sprintf("(SUDPH) re-register from %v@%v, address unchanged", pk, fromAddr))
					}
				}
			}
		}
	}(pk, remoteAddr, conn)
}

// logSUDPHPacket records the arrival of an inbound SUDPH datagram.
//
// It is on the hottest path in the address resolver: every visor in the
// network sends a keepalive here on a short timer, and this runs once per
// datagram. Two things therefore matter.
//
// The payload is not logged. It used to be formatted as string(data), which
// copies the whole datagram on every packet whether or not the level is on,
// because the conversion happens at the call site before the logger ever
// sees it. The bytes are also not worth having: a packet is either one of
// two fixed control words, which the branches below already report, or a
// visor's local-address JSON, which the re-bind line reports. Only the
// length is kept, in case a peer starts sending something unexpected.
//
// The level is trace, and guarded. Per-packet lines are noise in aggregate,
// and reaching a logrus entry at all allocates even when the entry is
// discarded, so the gate has to be here rather than inside logging.
func logSUDPHPacket(log logging.FieldLogger, pk cipher.PubKey, fromAddr string, data []byte) {
	if !logging.TraceEnabled() {
		return
	}
	logging.Trace(log, fmt.Sprintf("(SUDPH) new packet from %v@%v: %d bytes", pk, fromAddr, len(data)))
}

// cleanupUDPConn removes the connection from the map (if it's still the same one)
// and closes it. The identity check prevents a replaced connection's goroutine
// from accidentally removing the new connection from the map.
func (a *API) cleanupUDPConn(pk cipher.PubKey, conn net.Conn) {
	a.udpConnsMu.Lock()
	if current, ok := a.udpConns[pk]; ok && current == conn {
		delete(a.udpConns, pk)
		a.reach.setLive(pk, false)
	}
	a.udpConnsMu.Unlock()

	if err := conn.Close(); err != nil {
		a.log.WithError(err).Debugf("Failed to close SUDPH connection for %v", pk)
	}
}

func sameIP(addr1, addr2 string) bool {
	host1, _, err := net.SplitHostPort(addr1)
	if err != nil {
		return false
	}

	host2, _, err := net.SplitHostPort(addr2)
	if err != nil {
		return false
	}

	return host1 == host2
}
