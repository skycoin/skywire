// Package api pkg/dmsg/discovery/api/api.go c3-net-discovery
package api

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/fastjson"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
)

var log = logging.MustGetLogger("dmsg-discovery")

var json = fastjson.JSON

// WhitelistPKs holds the keys allowed to call the bulk deregistration endpoint.
var WhitelistPKs = httpauth.NewWhitelist()

const maxGetAvailableServersResult = 512

// maxBatchEntriesKeys caps one batchEntries request, which costs a store lookup
// per key. No client in the tree uses the endpoint, so this is generous.
const maxBatchEntriesKeys = 1000

// API represents the api of the dmsg-discovery service`
type API struct {
	// Stats, when set, adds the process and traffic charts to the status page.
	Stats *charts.ServiceStats

	// srvHealth reads registered servers' load for the status page.
	srvHealth atomic.Pointer[serverHealth]

	http.Handler
	metrics                     metrics.Metrics
	db                          store.Storer
	reqsInFlightCountMiddleware *metricsutil.RequestsInFlightCountMiddleware
	testMode                    bool
	startedAt                   time.Time
	enableLoadTesting           bool
	dmsgAddr                    string
	DmsgServers                 []string
	authPassphrase              string
	OfficialServers             map[string]bool

	// chartsPage is set once StartCharts runs; until then / answers 404.
	chartsPage atomic.Pointer[charts.Page]

	// dhtMirror mirrors entries to the DHT under the visor's PK-derived target, signed with its
	// own key, and propagates deletes so stale targets do not pile up.
	dhtMirror interface {
		Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
		Delete(subjectPK cipher.PubKey)
	}

	// clientEntryTTL is the Redis expiry of client entries, so crashed visors do not linger
	// with stale delegated_servers. 0 means no expiry.
	clientEntryTTL time.Duration

	// allClientsCache caches the servers/clients endpoints, since each miss is a full Redis
	// read of every client entry, at most once per allClientsCacheTTL.
	allClientsMu     sync.Mutex
	allClientsCache  []*disc.Entry
	allClientsAt     time.Time
	allClientsErr    error
	allClientsSingle singleflight // dedupes concurrent refreshes

	// byServerCache is the grouped form of allClientsCache, built once per
	// refresh instead of hex-encoding every key on each request.
	byServerMu    sync.Mutex
	byServerFor   []*disc.Entry
	byServerCache map[string][]string

	// cxoPublisher mirrors entry changes into a CXO feed. It is nil if DMSG is off or binding
	// failed, so callers must check and HTTP still works.
	cxoPublisher *ClientsByServerCXOPublisher
}

// singleflight makes concurrent callers wait on one refresh instead of each hitting Redis.
type singleflight struct {
	mu   sync.Mutex
	done chan struct{}
}

// allClientsCacheTTL is the freshness window of the clients cache. It is below the 1 minute
// client update interval and keeps Redis load independent of request rate.
const allClientsCacheTTL = 15 * time.Second

// allClientsRefreshTimeout bounds one refresh of that response.
const allClientsRefreshTimeout = 30 * time.Second

// maxBodyBytes caps a request body. Every legitimate body here is under
// 100 KiB, the largest a key list of all ~1150 visors (2026-10-05).
const maxBodyBytes = 1 << 20

// New returns a new API that can be served. clientEntryTTL is the client entry expiry, and
// 0 disables it.
func New(log logging.FieldLogger, db store.Storer, m metrics.Metrics, testMode, enableLoadTesting, enableMetrics bool, dmsgAddr, authPassphrase string, clientEntryTTL time.Duration) *API {
	if log == nil {
		log = logging.MustGetLogger("dmsg_disc")
	}

	if db == nil {
		panic("cannot create new api without a store.Storer")
	}

	r := httputil.NewRouter()
	api := &API{
		Handler:                     r,
		metrics:                     m,
		db:                          db,
		testMode:                    testMode,
		startedAt:                   time.Now(),
		enableLoadTesting:           enableLoadTesting,
		reqsInFlightCountMiddleware: metricsutil.NewRequestsInFlightCountMiddleware(),
		dmsgAddr:                    dmsgAddr,
		DmsgServers:                 []string{},
		authPassphrase:              authPassphrase,
		OfficialServers:             make(map[string]bool),
		clientEntryTTL:              clientEntryTTL,
	}

	// Rate limit before RealIP, since it keys on the authenticated dmsg PK that RealIP would
	// overwrite from a spoofable header. Skipped under load testing.
	if !enableLoadTesting {
		r.Use(newRemoteRateLimiter().middleware)
	}
	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)
	r.Use(httputil.LimitBody(maxBodyBytes))
	// gzip JSON, since dmsg relays every byte, but only bodies over CompressMinBytes, as small
	// ones cost more in flate state than they save.
	r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
	if enableMetrics {
		r.Use(api.reqsInFlightCountMiddleware.Handle)
		r.Use(metricsutil.RequestDurationMiddleware)
	}
	r.Use(httputil.SetLoggerMiddleware(log))

	r.Get("/dmsg-discovery/inbox/{pk}", api.getInbox())
	r.Post("/dmsg-discovery/inbox/{pk}", api.setInbox())
	r.Get("/dmsg-discovery/entry/{pk}", api.getEntry())
	r.Post("/dmsg-discovery/entry/", api.setEntry())
	r.Post("/dmsg-discovery/entry/{pk}", api.setEntry())
	r.Delete("/dmsg-discovery/entry", api.delEntry())
	r.Get("/dmsg-discovery/entries", api.allEntries())
	r.Post("/dmsg-discovery/entries/batch", api.batchEntries())
	r.Get("/dmsg-discovery/visorEntries", api.allVisorEntries())
	r.Delete("/dmsg-discovery/deregister", api.deregisterEntry())
	r.Get("/dmsg-discovery/available_servers", api.getAvailableServers())
	r.Get("/dmsg-discovery/all_servers", api.getAllServers())
	r.Get("/dmsg-discovery/servers/clients", api.allClientsByServer())
	r.Get("/dmsg-discovery/server/{pk}/clients", api.clientsByServer())
	r.Get("/uptimes", api.getUptimes)
	r.Post("/uptimes", api.postUptimes)
	r.Get("/health", api.serviceHealth)
	r.Get("/", api.ChartsPage)

	return api
}

// SetDHTMirror sets a mirror that publishes entries to the DHT on every
// successful SetEntry and removes them from the DHT on DelEntry.
func (a *API) SetDHTMirror(m interface {
	Mirror(subjectPK cipher.PubKey, entry any, seq uint64)
	Delete(subjectPK cipher.PubKey)
}) {
	a.dhtMirror = m
}

// SetClientsByServerCXOPublisher installs the CXO publisher for entry events. nil disables
// it, and it is a no-op until set.
func (a *API) SetClientsByServerCXOPublisher(p *ClientsByServerCXOPublisher) {
	a.cxoPublisher = p
}

// WarmCXOFromStore fills the CXO tree from the store after a restart, so early subscribers
// do not time out. Best effort, with oldEntry=nil so nothing is skipped.
func (a *API) WarmCXOFromStore(ctx context.Context, log logging.FieldLogger) {
	if a == nil || a.cxoPublisher == nil {
		return
	}
	entries, err := a.db.AllClientEntries(ctx)
	if err != nil {
		log.WithError(err).Warn("CXO warm: failed to list client entries")
		return
	}
	warmed := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if entry == nil || entry.Client == nil {
			continue
		}
		a.cxoPublisher.PublishSetEntry(nil, entry)
		warmed++
	}
	log.WithField("entries", warmed).Info("CXO warm: pre-populated publisher tree from store")
}

// BackfillDHTMirror mirrors all stored entries to the DHT, so it has the full set at
// startup.
func (a *API) BackfillDHTMirror(ctx context.Context, log logging.FieldLogger) {
	if a.dhtMirror == nil {
		return
	}
	pks, err := a.db.AllEntries(ctx)
	if err != nil {
		log.WithError(err).Warn("DHT backfill: failed to list entries")
		return
	}
	mirrored := 0
	for _, pkHex := range pks {
		if ctx.Err() != nil {
			break
		}
		var pk cipher.PubKey
		if err := pk.Set(pkHex); err != nil {
			continue
		}
		entry, err := a.db.Entry(ctx, pk)
		if err != nil || entry == nil {
			continue
		}
		a.dhtMirror.Mirror(entry.Static, entry, entry.Sequence)
		mirrored++
	}
	log.WithField("count", mirrored).Info("DHT backfill complete")
}

func (a *API) log(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

// logServerRegistration logs a dmsg server registration with reason, so restarts and key
// collisions can be told apart.
func (a *API) logServerRegistration(r *http.Request, entry *disc.Entry, prevSeq uint64, reason string) {
	a.log(r).WithField("server_pk", entry.Static).
		WithField("address", entry.Server.Address).
		WithField("sequence", entry.Sequence).
		WithField("prev_sequence", prevSeq).
		WithField("src", r.RemoteAddr).
		WithField("reason", reason).
		Info("dmsg-server entry registration")
}

// RunBackgroundTasks is goroutine which runs in background periodic tasks of dmsg-discovery.
func (a *API) RunBackgroundTasks(ctx context.Context, log logging.FieldLogger) {
	ticker := time.NewTicker(time.Second * 10)
	defer ticker.Stop()
	reconcile := time.NewTicker(clientsByServerReconcileEvery)
	defer reconcile.Stop()
	a.updateInternalState(ctx, log)
	for {
		select {
		case <-ctx.Done():
			return
		case <-reconcile.C:
			readAt := time.Now()
			entries, err := a.db.AllClientEntries(ctx)
			if err != nil {
				log.WithError(err).Debug("Failed to read the clients for the clients-by-server feed")
				continue
			}
			a.cxoPublisher.Reconcile(entries, readAt)
		case <-ticker.C:
			a.updateInternalState(ctx, log)
		}
	}
}

// AllServers is used to get all the available servers registered to the dmsg-discovery.
func (a *API) AllServers(ctx context.Context, _ logging.FieldLogger) (entries []*disc.Entry, err error) {
	entries, err = a.db.AllServers(ctx)
	if err != nil {
		return entries, err
	}
	return entries, err
}

// getEntry returns the entry for a public key.
// GET /dmsg-discovery/entry/:pk
func (a *API) getEntry() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		staticPK := cipher.PubKey{}
		if err := staticPK.UnmarshalText([]byte(r.PathValue("pk"))); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}

		entry, err := a.db.Entry(r.Context(), staticPK)

		// If we make sure that every error is handled then we can
		// remove the if and make the entry return the switch default
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, entry)
	}
}

// allEntries returns all client entries connected to dmsg.
// GET /dmsg-discovery/entries
func (a *API) allEntries() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := a.db.AllEntries(r.Context())
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// batchEntries returns entries for the PKs in a JSON array of hex strings.
// POST /dmsg-discovery/entries/batch
func (a *API) batchEntries() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var pks []string
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			a.handleError(w, r, fmt.Errorf("%w: %w", disc.ErrBadInput, readErr))
			return
		}
		if err := json.Unmarshal(body, &pks); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}
		if len(pks) > maxBatchEntriesKeys {
			a.handleError(w, r, fmt.Errorf("%w: more than %d keys", disc.ErrBadInput, maxBatchEntriesKeys))
			return
		}

		result := make(map[string]*disc.Entry)
		for _, pkStr := range pks {
			pk := cipher.PubKey{}
			if err := pk.UnmarshalText([]byte(strings.TrimSpace(pkStr))); err != nil {
				continue
			}
			entry, err := a.db.Entry(r.Context(), pk)
			if err != nil {
				continue
			}
			result[pkStr] = entry
		}

		httputil.WriteJSON(w, r, http.StatusOK, result)
	}
}

// allVisorEntries returns all visor client entries connected to dmsg.
// GET /dmsg-discovery/visorEntries
func (a *API) allVisorEntries() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := a.db.AllVisorEntries(r.Context())
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// deregisterEntry deletes a client entry at the network monitor's request.
// DELETE /dmsg-discovery/deregister/:pk
func (a *API) deregisterEntry() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Info("Deregistration process started.")

		if _, status, err := WhitelistPKs.Authorize(r); err != nil {
			log.WithError(err).Error("Deregistration process interrupt.")
			w.WriteHeader(status)
			return
		}

		keys, err := httpauth.ReadKeyList(r)
		if err != nil {
			log.WithError(err).Error("Deregistration process interrupt.")
			a.handleError(w, r, disc.ErrBadInput)
			return
		}

		for _, key := range keys {
			old, _ := a.db.Entry(r.Context(), key) //nolint:errcheck // nil publishes nothing
			err := a.db.DelEntry(r.Context(), key)
			if err != nil {
				log.WithFields(logging.Fields{"PK": key.Hex(), "Step": "Delete Entry"}).Error("Deregistration process interrupt.")
				a.handleError(w, r, err)
				return
			}
			if a.dhtMirror != nil {
				a.dhtMirror.Delete(key)
			}
			a.cxoPublisher.PublishDelEntry(old)
		}
		log.WithFields(logging.Fields{"Number of Keys": len(keys), "Keys": keys}).Info("Deregistration process completed.")
		httputil.WriteJSON(w, r, http.StatusOK, nil)
	}
}

// setEntry adds or updates an entry, which must be signed by the same instance that made it.
// POST /dmsg-discovery/entry/[?timeout={true|false}] with the serialized entry.
func (a *API) setEntry() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := r.Body.Close(); err != nil {
				log.WithError(err).Warn("Failed to decode HTTP response body")
			}
		}()

		// The configured client TTL prunes visors that died without updating delegated_servers. 0
		// means no expiry.
		entryTimeout := a.clientEntryTTL

		// Legacy override: older (pre-v0.5.0) visors sent ?timeout=true
		// and expected a short TTL. Preserve that behavior for them.
		if timeout := r.URL.Query().Get("timeout"); timeout == "true" {
			entryTimeout = store.DefaultTimeout
		}
		entry := new(disc.Entry)
		if err := json.NewDecoder(r.Body).Decode(entry); err != nil {
			a.handleError(w, r, fmt.Errorf("%w: %w", disc.ErrUnexpected, err))
			return
		}

		if !a.serverAddressAllowed(entry.Server) {
			a.handleError(w, r, disc.ErrValidationServerAddress)
			return
		}

		validateTimestamp := !a.enableLoadTesting
		// we donot validate timestamp when entry is a client as the client no longer updates itself
		// periodically and so the timestamp is never updated
		if entry.Client != nil {
			validateTimestamp = false
		}
		if err := entry.Validate(validateTimestamp); err != nil {
			a.handleError(w, r, err)
			return
		}

		if !a.enableLoadTesting {
			if err := entry.VerifySignature(); err != nil {
				a.handleError(w, r, disc.ErrUnauthorized)
				return
			}
		}

		a.assignServerType(entry)

		// Recover previous entry. If key not found we insert with sequence 0
		// If there was a previous entry we check the new one is a valid iteration
		oldEntry, err := a.db.Entry(r.Context(), entry.Static)

		// Log server registrations only on a change (first, sequence not +1, or new address), so a
		// colliding key shows up. It is before the iteration check to log rejects.
		if entry.Server != nil {
			var prevSeq uint64
			var prevAddr string
			known := err == nil && oldEntry != nil
			if known {
				prevSeq = oldEntry.Sequence
				if oldEntry.Server != nil {
					prevAddr = oldEntry.Server.Address
				}
			}
			switch {
			case !known:
				a.logServerRegistration(r, entry, prevSeq, "new")
			case entry.Sequence != prevSeq+1:
				a.logServerRegistration(r, entry, prevSeq, "sequence-gap")
			case prevAddr != entry.Server.Address:
				a.logServerRegistration(r, entry, prevSeq, "address-changed")
			}
		}

		if err == disc.ErrKeyNotFound {
			setErr := a.db.SetEntry(r.Context(), entry, entryTimeout)
			if setErr != nil {
				a.handleError(w, r, setErr)
				return
			}

			// Mirror to DHT under the visor's PK.
			if a.dhtMirror != nil {
				a.dhtMirror.Mirror(entry.Static, entry, entry.Sequence)
			}

			// Best-effort CXO mirror. The publisher ignores server entries.
			a.cxoPublisher.PublishSetEntry(nil, entry)

			// Record heartbeat for uptime tracking on new client entries.
			if entry.Client != nil {
				_ = a.db.RecordHeartbeat(r.Context(), entry.Static, entry.ClientType) //nolint:errcheck
			}

			httputil.WriteJSON(w, r, http.StatusOK, disc.MsgEntrySet)

			return
		} else if err != nil {
			a.handleError(w, r, err)
			return
		}

		if !a.enableLoadTesting {
			if err := oldEntry.ValidateIteration(entry); err != nil {
				a.handleError(w, r, err)
				return
			}
		}

		if err := a.db.SetEntry(r.Context(), entry, entryTimeout); err != nil {
			a.handleError(w, r, err)
			return
		}

		// Mirror to DHT under the visor's PK.
		if a.dhtMirror != nil {
			a.dhtMirror.Mirror(entry.Static, entry, entry.Sequence)
		}

		// CXO mirror — diff old vs new DelegatedServers so subscribers
		// see clean adds/removes for the (server, client) pairs.
		a.cxoPublisher.PublishSetEntry(oldEntry, entry)

		// Record heartbeat for uptime tracking on client entry updates.
		if entry.Client != nil {
			_ = a.db.RecordHeartbeat(r.Context(), entry.Static, entry.ClientType) //nolint:errcheck
		}

		httputil.WriteJSON(w, r, http.StatusOK, disc.MsgEntryUpdated)
	}
}

// delEntry deletes the entry for a public key.
// DELETE /dmsg-discovery/entry with the serialized entry.
func (a *API) delEntry() func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close() //nolint:errcheck
		entry := new(disc.Entry)
		if err := json.NewDecoder(r.Body).Decode(entry); err != nil {
			a.handleError(w, r, fmt.Errorf("%w: %w", disc.ErrUnexpected, err))
			return
		}

		validateTimestamp := !a.enableLoadTesting
		// we donot validate timestamp when entry is a client as the client no longer updates itself
		// periodically and so the timestamp is never updated
		if entry.Client != nil {
			validateTimestamp = false
		}
		if err := entry.Validate(validateTimestamp); err != nil {
			a.handleError(w, r, err)
			return
		}

		if !a.enableLoadTesting {
			if err := entry.VerifySignature(); err != nil {
				a.handleError(w, r, disc.ErrUnauthorized)
				return
			}
		}

		if err := a.authorizeDelete(r, entry); err != nil {
			a.handleError(w, r, err)
			return
		}

		// Read the entry before deleting it so CXO knows what to tombstone. A fetch failure only
		// skips the tombstones.
		var preDelEntry *disc.Entry
		if a.cxoPublisher != nil {
			if existing, ferr := a.db.Entry(r.Context(), entry.Static); ferr == nil {
				preDelEntry = existing
			}
		}

		err := a.db.DelEntry(r.Context(), entry.Static)

		// If we make sure that every error is handled then we can
		// remove the if and make the entry return the switch default
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		if a.dhtMirror != nil {
			a.dhtMirror.Delete(entry.Static)
		}

		// CXO mirror: tombstone every (server, client) pair the
		// deleted client entry was previously delegated to.
		a.cxoPublisher.PublishDelEntry(preDelEntry)

		httputil.WriteJSON(w, r, http.StatusOK, disc.MsgEntryDeleted)
	}
}

// getAvailableServers returns all available server entries as JSON.
// GET /dmsg-discovery/available_servers
func (a *API) getAvailableServers() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := a.db.AvailableServers(r.Context(), maxGetAvailableServersResult)
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		if len(entries) == 0 {
			httputil.WriteJSON(w, r, http.StatusNotFound, disc.HTTPMessage{
				Code:    http.StatusNotFound,
				Message: disc.ErrNoAvailableServers.Error(),
			})

			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// getAllServers returns all server entries as JSON.
// GET /dmsg-discovery/all_servers
func (a *API) getAllServers() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := a.db.AllServers(r.Context())
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		if len(entries) == 0 {
			httputil.WriteJSON(w, r, http.StatusNotFound, disc.HTTPMessage{
				Code:    http.StatusNotFound,
				Message: disc.ErrNoAvailableServers.Error(),
			})

			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// getCachedAllClientEntries refreshes at most once per allClientsCacheTTL, with concurrent
// callers sharing one fetch to stop a thundering herd on Redis.
func (a *API) getCachedAllClientEntries(ctx context.Context) ([]*disc.Entry, error) {
	a.allClientsMu.Lock()
	if time.Since(a.allClientsAt) < allClientsCacheTTL && a.allClientsCache != nil {
		entries := a.allClientsCache
		err := a.allClientsErr
		a.allClientsMu.Unlock()
		return entries, err
	}

	// Stale or empty. See if a refresh is already in flight.
	a.allClientsSingle.mu.Lock()
	inflight := a.allClientsSingle.done
	if inflight == nil {
		inflight = make(chan struct{})
		a.allClientsSingle.done = inflight
		a.allClientsSingle.mu.Unlock()
		a.allClientsMu.Unlock()

		defer func() {
			a.allClientsSingle.mu.Lock()
			a.allClientsSingle.done = nil
			close(inflight)
			a.allClientsSingle.mu.Unlock()
		}()

		// Others wait for this result too, so it does not end with this request.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), allClientsRefreshTimeout)
		defer cancel()
		entries, err := a.db.AllClientEntries(refreshCtx)

		a.allClientsMu.Lock()
		a.allClientsCache = entries
		a.allClientsErr = err
		a.allClientsAt = time.Now()
		a.allClientsMu.Unlock()
		return entries, err
	}
	a.allClientsSingle.mu.Unlock()
	a.allClientsMu.Unlock()

	// Wait for the existing refresh. Honor caller cancellation so a
	// dying request doesn't linger here.
	select {
	case <-inflight:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	a.allClientsMu.Lock()
	entries := a.allClientsCache
	err := a.allClientsErr
	a.allClientsMu.Unlock()
	return entries, err
}

// allClientsByServer returns client PKs grouped by delegated server.
// GET /dmsg-discovery/servers/clients
func (a *API) allClientsByServer() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := a.getCachedAllClientEntries(r.Context())
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, a.clientsGroupedByServer(entries))
	}
}

// clientsByServer returns the client PKs delegated to one server.
// GET /dmsg-discovery/server/{pk}/clients
func (a *API) clientsByServer() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serverPK := cipher.PubKey{}
		if err := serverPK.UnmarshalText([]byte(r.PathValue("pk"))); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}

		entries, err := a.getCachedAllClientEntries(r.Context())
		if err != nil {
			a.handleError(w, r, err)
			return
		}

		var result []string
		for _, entry := range entries {
			if entry.Client == nil {
				continue
			}
			if slices.Contains(entry.Client.DelegatedServers, serverPK) {
				result = append(result, entry.Static.Hex())
			}
		}

		httputil.WriteJSON(w, r, http.StatusOK, result)
	}
}

// GET /uptimes — visor uptime summaries.
// Query params: v=v2 (daily percentages), v=v3 (+ timeline), visors=pk1;pk2 (filter).
func (a *API) getUptimes(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("v")
	visorsParam := r.URL.Query().Get("visors")
	v2 := version == "v2" || version == "v3"
	timeline := version == "v3"

	summaries, err := a.db.GetAllVisorSummaries(r.Context(), v2, timeline)
	if err != nil {
		a.handleError(w, r, err)
		return
	}

	if visorsParam != "" {
		want := make(map[string]struct{})
		for pk := range strings.SplitSeq(visorsParam, ";") {
			pk = strings.TrimSpace(pk)
			if pk != "" {
				want[pk] = struct{}{}
			}
		}
		filtered := make([]store.VisorSummary, 0)
		for _, s := range summaries {
			if _, ok := want[s.PK.Hex()]; ok {
				filtered = append(filtered, s)
			}
		}
		summaries = filtered
	}

	if summaries == nil {
		summaries = []store.VisorSummary{}
	}
	httputil.WriteJSON(w, r, http.StatusOK, summaries)
}

// bulkUptimesRequest is the JSON body for POST /uptimes.
type bulkUptimesRequest struct {
	PKs     []string `json:"pks"`
	Version string   `json:"v,omitempty"`
}

// POST /uptimes — bulk visor uptime query. Body: {"pks": [...], "v": "v2"}
func (a *API) postUptimes(w http.ResponseWriter, r *http.Request) {
	var req bulkUptimesRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	v2 := req.Version == "v2" || req.Version == "v3"
	timeline := req.Version == "v3"

	summaries, err := a.db.GetAllVisorSummaries(r.Context(), v2, timeline)
	if err != nil {
		a.handleError(w, r, err)
		return
	}

	if len(req.PKs) > 0 {
		want := make(map[string]struct{}, len(req.PKs))
		for _, pk := range req.PKs {
			pk = strings.TrimSpace(pk)
			if pk != "" {
				want[pk] = struct{}{}
			}
		}
		filtered := make([]store.VisorSummary, 0)
		for _, s := range summaries {
			if _, ok := want[s.PK.Hex()]; ok {
				filtered = append(filtered, s)
			}
		}
		summaries = filtered
	}

	if summaries == nil {
		summaries = []store.VisorSummary{}
	}
	httputil.WriteJSON(w, r, http.StatusOK, summaries)
}

func (a *API) serviceHealth(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, httputil.HealthCheckResponse{
		ServiceName: "dmsg-discovery",
		BuildInfo:   info,
		StartedAt:   a.startedAt,
		DmsgAddr:    a.dmsgAddr,
		DmsgServers: a.DmsgServers,
	})
}

// isLoopbackAddr checks if string is loopback interface
func isLoopbackAddr(addr string) (bool, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, err
	}

	if host == "" {
		return true, nil
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return false, nil
	}
	return ip.IsLoopback(), nil
}

func (a *API) updateInternalState(ctx context.Context, logger logging.FieldLogger) {
	err := a.db.RemoveOldServerEntries(ctx)
	if err != nil {
		logger.WithError(err).Errorf("failed to check and remove servers entries")
		return
	}

	// Drop "clients" set members whose keys expired, and give the TTL to entries written before
	// the TTL existed.
	if a.clientEntryTTL > 0 {
		removed, ttlSet, err := a.db.RemoveStaleClientEntries(ctx, a.clientEntryTTL)
		if err != nil {
			logger.WithError(err).Warn("failed to clean stale client entries")
		} else if removed > 0 || ttlSet > 0 {
			logger.Infof("Client entry cleanup: removed %d stale set members, applied TTL to %d legacy entries", removed, ttlSet)
		}
	}

	serversCount, clientsCount, err := a.db.CountEntries(ctx)
	if err != nil {
		logger.WithError(err).Errorf("failed to get clients and servers count")
		return
	}

	a.metrics.SetClientsCount(clientsCount)
	a.metrics.SetServersCount(serversCount)
}

// clientsGroupedByServer groups client PKs by delegated server. The result
// is reused while entries is the same cached slice and must not be mutated.
func (a *API) clientsGroupedByServer(entries []*disc.Entry) map[string][]string {
	a.byServerMu.Lock()
	defer a.byServerMu.Unlock()
	if a.byServerCache != nil && len(a.byServerFor) == len(entries) &&
		(len(entries) == 0 || &a.byServerFor[0] == &entries[0]) {
		return a.byServerCache
	}
	result := make(map[string][]string)
	for _, entry := range entries {
		if entry.Client == nil {
			continue
		}
		clientPK := entry.Static.Hex()
		for _, serverPK := range entry.Client.DelegatedServers {
			sHex := serverPK.Hex()
			result[sHex] = append(result[sHex], clientPK)
		}
	}
	a.byServerFor, a.byServerCache = entries, result
	return result
}
