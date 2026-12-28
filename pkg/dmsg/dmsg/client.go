// Package dmsg pkg/dmsg/dmsg/client.go c1-net-dmsg
package dmsg

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// entryCacheEntry holds a cached discovery entry with a timestamp.
type entryCacheEntry struct {
	entry     *disc.Entry
	fetchedAt time.Time
}

// entryCacheTTL is how long a discovery entry is reused. Keep it well above the 30s tracker
// cycle, or every cycle misses and bursts discovery dials (error 202).
const entryCacheTTL = 5 * time.Minute

// entryStaleMaxAge bounds using an old entry when a fresh lookup fails. Peer entries change
// only on a server reconnect, so a stale one is better than none.
const entryStaleMaxAge = time.Hour

// SessionDialCallback is triggered BEFORE a session is dialed to.
// If a non-nil error is returned, the session dial is instantly terminated.
type SessionDialCallback func(network, addr string) (err error)

// SessionDisconnectCallback triggers after a session is closed.
type SessionDisconnectCallback func(network, addr string, err error)

// ClientCallbacks contains callbacks which a Client uses.
type ClientCallbacks struct {
	OnSessionDial       SessionDialCallback
	OnSessionDisconnect SessionDisconnectCallback
}

func (sc *ClientCallbacks) ensure() {
	if sc.OnSessionDial == nil {
		sc.OnSessionDial = func(network, addr string) (err error) { return nil } //nolint
	}
	if sc.OnSessionDisconnect == nil {
		sc.OnSessionDisconnect = func(network, addr string, err error) {} //nolint
	}
}

// Config configures a dmsg client entity.
type Config struct {
	MinSessions    int
	UpdateInterval time.Duration // Duration between discovery entry updates.

	// NoRegister stops publishing this client's entry. It stays dialable by anyone who knows its
	// servers, for read-only or discovery-less use.
	NoRegister bool
	// RelayOnly keeps only the relay session while one is attached and deletes the discovery
	// entry. Without a relay the client behaves normally.
	RelayOnly            bool
	Callbacks            *ClientCallbacks
	ClientType           string
	ConnectedServersType string
	Protocol             string

	// OnlyServers, when not nil, is the complete list of servers dialed, at these addresses.
	// The discovery is not asked for servers.
	OnlyServers []*disc.Entry

	// Carriers is the preferred order of "tcp", "ws", "wt", "quic" for reaching servers. Empty
	// means QUIC if advertised, else TCP. js/wasm uses ["ws"].
	Carriers []string

	// SkipSelfServer skips a server with this client's own PK, for a visor with an in-process
	// server. The standalone server's transit client needs its own PK, so default false.
	SkipSelfServer bool

	// SessionDialer dials carriers with no native dial, today "skynet://<pk>:<port>" relays
	// (see Client.AcceptRelaySession). nil leaves them undialable.
	SessionDialer SessionDialer

	// MaxRelayedStreams bounds streams relayed for AcceptRelaySession sessions. 0 refuses all,
	// so a client is not a relay unless configured.
	MaxRelayedStreams int
}

// Carrier names for Config.Carriers.
const (
	CarrierTCP  = "tcp"
	CarrierWS   = "ws"
	CarrierWT   = "wt"
	CarrierQUIC = "quic"

	// CarrierSkynet runs the session over a skywire route to a relay visor. The entry address
	// selects it, never Config.Carriers, and Config.SessionDialer dials it.
	CarrierSkynet = "skynet"
)

// SessionDialer dials a session over a non-native carrier. network is the carrier name and
// addr the server entry's address.
type SessionDialer func(ctx context.Context, network, addr string) (net.Conn, error)

// SkynetScheme prefixes the advertised address of a dmsg relay reachable over a
// skywire route: "skynet://<relay pk>:<dmsg port>". See SkynetAddr.
const SkynetScheme = "skynet://"

// SkynetAddr renders the address of a dmsg relay on the given port of visor pk, dialed over
// the skynet carrier.
func SkynetAddr(pk cipher.PubKey, port uint16) string {
	return SkynetScheme + pk.String() + ":" + strconv.Itoa(int(port))
}

// ParseSkynetAddr parses an address produced by SkynetAddr.
func ParseSkynetAddr(addr string) (cipher.PubKey, uint16, error) {
	var pk cipher.PubKey
	if !strings.HasPrefix(addr, SkynetScheme) {
		return pk, 0, fmt.Errorf("dmsg: %q is not a %s address", addr, SkynetScheme)
	}
	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(addr, SkynetScheme))
	if err != nil {
		return pk, 0, fmt.Errorf("dmsg: skynet address %q: %w", addr, err)
	}
	if err := pk.Set(host); err != nil {
		return pk, 0, fmt.Errorf("dmsg: skynet address %q: %w", addr, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return pk, 0, fmt.Errorf("dmsg: skynet address %q: %w", addr, err)
	}
	return pk, uint16(port), nil
}

// Ensure ensures all config values are set.
func (c *Config) Ensure() {
	if c.Callbacks == nil {
		c.Callbacks = new(ClientCallbacks)
	}
	c.Callbacks.ensure()
	// Default UpdateInterval to the client cadence, since the 1 minute fallback is the server's
	// and most callers build a Config literal.
	if c.UpdateInterval == 0 {
		c.UpdateInterval = DefaultUpdateInterval * 5
	}
}

// DefaultConfig returns the default configuration for a dmsg client entity.
func DefaultConfig() *Config {
	conf := &Config{
		MinSessions:    DefaultMinSessions,
		UpdateInterval: DefaultUpdateInterval * 5,
	}
	return conf
}

// Client represents a dmsg client entity.
type Client struct {
	ready     chan struct{}
	readyOnce sync.Once

	EntityCommon
	conf   *Config
	porter *netutil.Porter

	// traffic counts accepted streams per listening port once a service
	// turns it on (CountTraffic).
	traffic trafficRegistry

	// dialPaused holds the serve loop before it dials another server
	// session. Sessions already up stay up (SetDialPaused).
	dialPaused atomic.Bool

	initBO time.Duration // initial backoff duration (constant)
	bo     time.Duration // current backoff duration
	maxBO  time.Duration // maximum backoff duration
	factor float64       // multiplier for the backoff duration that is applied on every retry

	// routeCache maps destination client PK → server PK that last successfully
	// relayed to that destination. Evicted on failure.
	routeCache   map[cipher.PubKey]cipher.PubKey
	routeCacheMx sync.RWMutex

	// entryCache caches discovery entry lookups with TTL to avoid
	// re-querying HTTP discovery on every request.
	entryCache   map[cipher.PubKey]entryCacheEntry
	entryCacheMx sync.RWMutex

	// dialFail backs off failing destinations, since repeating the full dial ladder pegged a
	// browser CPU. Success clears it, and Port 0 means every port.
	dialFail   map[Addr]*dialFailState // Port 0 stands for every port
	dialFailMx sync.Mutex

	// carrierFailAt is when a server's carrier convergence last failed, to back off re-dialing
	// an unreachable preferred endpoint.
	carrierFailAt map[cipher.PubKey]time.Time
	// carrierLastErr is why convergence last failed per server, shown by SessionCarriers.
	// Guarded by carrierFailMx.
	carrierLastErr map[cipher.PubKey]string
	carrierFailMx  sync.Mutex

	// lostSession counts re-dials of dropped servers. Re-dialing the same one avoids a discovery
	// write (#4086), bounded by lostSessionMaxRetries.
	lostSession   map[cipher.PubKey]int
	lostSessionMx sync.Mutex

	// dialFlight allows one session dial per server, shared by all waiters (see
	// dialSessionOnce). Guarded by dialFlightMx.
	dialFlight   map[cipher.PubKey]*sessionDialFlight
	dialFlightMx sync.Mutex

	// convMx guards a runtime carrier override and the live discovery client, needed because
	// the default client's static seed shadows the rotating WT/QUIC fields.
	convMx           sync.RWMutex
	carriersOverride []string
	// quicStrikes counts young QUIC session deaths per server. At the limit TCP is used until
	// quicBadUntil. Guarded by convMx.
	quicStrikes  map[cipher.PubKey]int
	quicBadUntil map[cipher.PubKey]time.Time
	liveDisc     disc.APIClient

	// entryResolvers are consulted before the discovery, in AddEntryResolver order (see
	// EntryResolver).
	entryResolvers []EntryResolver

	// Lookup counters for diagnostics.
	LookupCacheHits    atomic.Int64 // resolved from entry cache
	LookupResolverHits atomic.Int64 // resolved from an injected EntryResolver
	LookupHTTPHits     atomic.Int64 // resolved from HTTP discovery
	LookupHTTPMisses   atomic.Int64 // HTTP discovery returned not found
	LookupStaleHits    atomic.Int64 // a failed lookup answered from an expired cached entry

	// pinnedFailures counts consecutive failed Serve passes when pinned with "dmsgServer". The
	// visor polls it to decide when to abort.
	pinnedFailures atomic.Int64

	errCh chan error
	done  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup // tracks background goroutines for clean shutdown
	sesMx sync.Mutex

	// closed stops new session goroutines once Close starts, so wg.Add cannot race wg.Wait.
	// Guarded by sessionsMx on both sides.
	closed bool

	// relaySessions are accepted relay sessions by peer PK, kept apart from sessions so nothing
	// treats them as servers. Guarded by relaySessionsMx.
	relaySessions   map[cipher.PubKey]*SessionCommon
	relaySessionsMx sync.Mutex

	// relayPeers are the nominated relays, with their port and per-nominee backoff. Guarded by
	// relayMx.
	relayPeers      map[cipher.PubKey]struct{}
	relayPort       uint16
	relayFailAt     map[cipher.PubKey]time.Time
	relayGen        uint64                      // bumped on every nomination change; the serve loop restarts its pass on a new value
	relayForwardBad map[dstPeer]time.Time       // relay side: peers that recently failed for a destination
	relayDialSkip   map[cipher.PubKey]time.Time // dialer side: destinations the relay recently failed to reach
	relayMx         sync.Mutex
}

// AddDiscovery adds another discovery to publish the entry to. discPK is unused on the
// client side. Safe before or after Serve.
func (c *Client) AddDiscovery(client disc.APIClient, discPK cipher.PubKey) {
	c.addDiscovery(client, "", "", discPK)
}

// SetDiscoveryClients replaces each endpoint's API client, keeping PKs, for example to wrap
// HTTP with dmsgfirst. Surplus clients are ignored.
func (c *Client) SetDiscoveryClients(clients []disc.APIClient) {
	c.setDiscoveryClients(clients)
}

// NewClient creates a dmsg client entity.
func NewClient(pk cipher.PubKey, sk cipher.SecKey, dc disc.APIClient, conf *Config) *Client {
	log := logging.MustGetLogger("dmsg_client")

	// Init config.
	if conf == nil {
		conf = DefaultConfig()
	}
	conf.Ensure()

	c := &Client{
		ready:      make(chan struct{}),
		porter:     netutil.NewPorter(netutil.PorterMinEphemeral),
		routeCache: make(map[cipher.PubKey]cipher.PubKey),
		entryCache: make(map[cipher.PubKey]entryCacheEntry),
		errCh:      make(chan error, 10),
		done:       make(chan struct{}),
		conf:       conf,
		initBO:     time.Second * 5,
		bo:         time.Second * 5,
		maxBO:      time.Minute,
		factor:     netutil.DefaultFactor,
	}

	// Init common fields.
	c.EntityCommon.init(pk, sk, dc, log, conf.UpdateInterval)
	c.EntityCommon.noRegister = conf.NoRegister
	c.EntityCommon.relayOnly = conf.RelayOnly
	c.EntityCommon.maxRelayedStreams = conf.MaxRelayedStreams
	// Relay acceptor hooks (client_relay.go) forward a relayed request over server sessions, or
	// reach an attached peer directly.
	c.relaySessions = make(map[cipher.PubKey]*SessionCommon)
	c.EntityCommon.relaySessionLookup = c.relaySession
	c.EntityCommon.forwardSessionsFunc = c.relayForwardSessions
	c.EntityCommon.forwardedFunc = c.setCachedRoute
	c.EntityCommon.forwardFailedFunc = c.noteRelayForwardFailure

	// Init callback: on set session.
	c.EntityCommon.setSessionCallback = func(ctx context.Context) error {
		// The first session publishes to discovery before Ready, so others can dial us at once.
		// Later sessions use the debounced nudge.
		select {
		case <-c.ready:
			// Already ready — nudge the update loop.
			c.nudgeEntryUpdate()
			return nil
		default:
		}
		// Publish on its own goroutine and close ready when it finishes or times out, since a
		// stalled synchronous publish wedged session setup and every retry (#3168).
		publishCtx, publishCancel := context.WithTimeout(ctx, entryUpdateAttemptTimeout)
		publishDone := make(chan error, 1)
		go func() {
			defer publishCancel()
			publishDone <- c.EntityCommon.updateClientEntry(publishCtx, c.done, c.conf.ClientType)
		}()
		select {
		case err := <-publishDone:
			if err != nil {
				c.log.WithError(err).Warn("Initial client entry update failed; loop will retry.")
			}
		case <-time.After(entryUpdateAttemptTimeout):
			c.log.Warn("Initial client entry update did not complete within bound; closing Ready and letting the loop retry.")
		case <-ctx.Done():
			return ctx.Err()
		}
		c.readyOnce.Do(func() { close(c.ready) })
		return nil
	}

	// Init callback: on delete session.
	c.EntityCommon.delSessionCallback = func(ctx context.Context) error {
		c.nudgeEntryUpdate()
		return nil
	}

	return c
}

// Type returns the client's type (should always be "dmsg").
func (*Client) Type() string {
	return Type
}

// Serve serves the client.
// It blocks until the client is closed.
func (ce *Client) Serve(ctx context.Context) {
	defer func() {
		ce.log.Debug("Stopped serving client!")
	}()

	cancellabelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	setupNodeTicker := time.NewTicker(1 * time.Minute)
	defer setupNodeTicker.Stop()
	// A parked loop also looks at its sessions now and then, in case a wake-up was dropped.
	parkedTicker := time.NewTicker(parkedCheckInterval)
	defer parkedTicker.Stop()

	go func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-ce.done:
			cancel()
		}
	}(cancellabelCtx)

	updateEntryLoopOnce := new(sync.Once)
	pingLoopOnce := new(sync.Once)
	reconnectLoopOnce := new(sync.Once)
	porterReapLoopOnce := new(sync.Once)
	reapLoopOnce := new(sync.Once)

	// A NoRegister client never posts. A RelayOnly one posts only while it has server sessions
	// and deletes the stale entry once on its relay.
	needInitialPost := !ce.noRegister
	staleEntryChecked := false

serve:
	for {
		if isClosed(ce.done) {
			return
		}
		if !ce.waitDialAllowed() {
			return
		}
		var entries []*disc.Entry
		var err error
		relayGen := ce.relayGeneration()
		ce.log.Debug("Discovering dmsg servers...")
		pinned := ctx.Value("dmsgServer") != nil
		pinnedAddr, _ := ctx.Value("dmsgServerAddr").(string)
		if pinned && pinnedAddr != "" {
			// pk@host:port skips discovery, which may be unreachable during bootstrap. A bad PK counts
			// as a pinned failure.
			if dmsgServer, ok := ctx.Value("dmsgServer").(string); ok {
				var pk cipher.PubKey
				if err := pk.Set(dmsgServer); err != nil {
					ce.log.WithError(err).
						WithField("dmsg_server", dmsgServer).
						Warn("Pinned dmsg server PK invalid; will retry.")
					entries = nil
				} else {
					entries = []*disc.Entry{{
						Static: pk,
						Server: &disc.Server{Address: pinnedAddr},
					}}
				}
			}
		} else if pinned {
			entries, err = ce.discoverServers(cancellabelCtx, true)
			if err != nil {
				ce.log.WithError(err).Warn("Failed to discover dmsg servers.")
				if cancellabelCtx.Err() != nil {
					return
				}
				ce.pinnedFailures.Add(1)
				ce.serveWait()
				continue
			}

			// Strict pinning keeps only the requested server, so a missing one retries instead of
			// connecting elsewhere.
			matched := false
			if dmsgServer, ok := ctx.Value("dmsgServer").(string); ok {
				for ind, entry := range entries {
					if entry.Static.Hex() == dmsgServer {
						entries = entries[ind : ind+1]
						matched = true
						break
					}
				}
			}
			if !matched {
				ce.log.WithField("dmsg_server", ctx.Value("dmsgServer")).
					Warn("Pinned dmsg server not in discovery; will retry.")
				entries = nil
			}
		} else if ctx.Value("setupNode") != nil {
			entries, err = ce.discoverServers(cancellabelCtx, true)
			if err != nil {
				ce.log.WithError(err).Warn("Failed to discover dmsg servers.")
				if cancellabelCtx.Err() != nil {
					return
				}
				ce.serveWait()
				continue
			}
		} else {
			// MinSessions 0 uses AllServers, since a full server drops out of available_servers but
			// must still be joined for rendezvous.
			entries, err = ce.discoverServers(cancellabelCtx, ce.MinSessions() == 0)
			if err != nil {
				ce.log.WithError(err).Warn("Failed to discover dmsg servers.")
				if cancellabelCtx.Err() != nil {
					return
				}
				ce.serveWait()
				continue
			}
		}
		// Dial relay nominees first. They count as entries so a client with no reachable server
		// can still attach.
		var relays []*disc.Entry
		if !pinned {
			relays = ce.relayEntries()
		}
		if len(entries) == 0 && !pinned {
			// With no discovery results, fall back to the seeded servers. Pinned paths must fail fast
			// and are not rerouted.
			if seeded := ce.seededServerEntries(); len(seeded) > 0 {
				ce.log.WithField("count", len(seeded)).
					Debug("No entries from discovery; falling back to seeded servers from config.")
				entries = seeded
			}
		}
		if len(entries) == 0 && len(relays) == 0 {
			// A satisfied client can have nothing to dial, since connected nominees are skipped, so
			// rest here instead of warning and backing off.
			if ce.MinSessions() != 0 && ce.sessionsSatisfied() {
				for ce.MinSessions() != 0 && ce.sessionsSatisfied() {
					select {
					case <-ce.done:
						return
					case <-parkedTicker.C:
					case err := <-ce.errCh:
						ce.log.WithError(err).Debug("Session stopped.")
						if isClosed(ce.done) {
							return
						}
					}
				}
				continue
			}
			ce.log.Warnf("No entries found. Retrying after %s...", ce.bo.String())
			if pinned {
				ce.pinnedFailures.Add(1)
			}
			ce.serveWait()
			continue
		}
		// Order servers by random selection weighted by AvailableSessions (Efraimidis-Spirakis), so
		// small servers are not overloaded. Zero weighs 1.
		type weightedEntry struct {
			entry *disc.Entry
			key   float64
		}
		weighted := make([]weightedEntry, len(entries))
		for i, entry := range entries {
			w := 1.0
			if entry.Server != nil && entry.Server.AvailableSessions > 0 {
				w = float64(entry.Server.AvailableSessions)
			}
			u := rand.Float64() //nolint:gosec // weighting, not cryptography; v2 seeds it per process
			if u <= 0 {
				u = math.SmallestNonzeroFloat64
			}
			weighted[i] = weightedEntry{entry: entry, key: math.Pow(u, 1.0/w)}
		}
		slices.SortStableFunc(weighted, func(a, b weightedEntry) int {
			return cmp.Compare(b.key, a.key)
		})
		for i := range weighted {
			entries[i] = weighted[i].entry
		}
		if len(relays) > 0 {
			entries = append(relays, entries...)
		}

		if needInitialPost && !(ce.relayOnly && !ce.hasServerSession()) {
			// use this for put protocol type of client to disc, for dicision part of dmsg-server
			err = ce.initilizeClientEntry(cancellabelCtx, ce.conf.ClientType, ce.conf.Protocol)
			if err != nil {
				ce.log.WithError(err).Warn("Initial post entry failed")
			} else {
				ce.log.Info("Initial post entry succeeded")
				needInitialPost = false
			}
		}
		if (ce.noRegister || (ce.relayOnly && ce.hasRelaySession())) && !staleEntryChecked {
			staleEntryChecked = true
			go ce.deleteOwnEntry(cancellabelCtx)
		}

		for n, entry := range entries {
			if isClosed(ce.done) {
				return
			}
			if ce.dialPaused.Load() {
				continue serve
			}
			if ce.relayGeneration() != relayGen {
				// Nominees changed during this pass (the wake-up sentinel is only
				// heard while parked): rebuild the list with them in front.
				continue serve
			}
			if ce.relayBackedOff(entry.Static) {
				// A relay backed off after this list was built must not be re-dialed now.
				continue
			}

			// A visor with an in-process server must not session to itself. Gated on SkipSelfServer
			// because the standalone server's transit client does.
			if ce.conf.SkipSelfServer && entry.Static == ce.pk {
				continue
			}

			// Skip dmsg servers without user specific types: official, community, all
			if ce.conf.ConnectedServersType == "official" {
				if entry.Server.ServerType != "official" {
					continue
				}
			} else if ce.conf.ConnectedServersType == "community" {
				if entry.Server.ServerType != "community" {
					continue
				}
			}

			// If MinSessions is set to 0 then we connect to all available servers.
			// If MinSessions is not 0 AND we have enough sessions, we wait for error or done signal.
			for ce.MinSessions() != 0 && ce.sessionsSatisfied() {
				select {
				case <-ce.done:
					return
				case <-parkedTicker.C:
				case err := <-ce.errCh:
					ce.log.WithError(err).Debug("Session stopped.")
					if isClosed(ce.done) {
						return
					}
					if errors.Is(err, errRelayNominated) {
						// Restart with new nominees first, else every remaining server would be dialed and never
						// the relay.
						continue serve
					}
					// Re-dial the lost server first, since keeping DelegatedServers unchanged avoids a
					// discovery PutEntry (#4086).
					if ce.redialLostSession(cancellabelCtx) {
						continue
					}
				}
			}

			if err := ce.EnsureSession(cancellabelCtx, entry); err != nil {
				if cancellabelCtx.Err() != nil {
					ce.log.WithField("remote_pk", entry.Static).WithError(err).Warn("Failed to establish session.")
					return
				}
				if ce.isRelayPeer(entry.Static) {
					// A nominee that refused us or has no acceptor: leave it alone for
					// a while and carry on with the servers.
					ce.noteRelayFailure(entry.Static, relayBackoffFor(err))
				}
				// we send an error if this is the last server
				if n == (len(entries) - 1) {
					if !isClosed(ce.done) {
						ce.sesMx.Lock()
						select {
						case ce.errCh <- err:
						default:
							ce.log.WithError(err).Warn("Error channel full, dropping error.")
						}
						ce.sesMx.Unlock()
					}
					// Only backoff after all servers have been tried
					ce.log.WithField("current_backoff", ce.bo.String()).
						Warn("All servers failed, backing off.")
					if pinned {
						ce.pinnedFailures.Add(1)
					}
					ce.serveWait()
				}
				ce.log.WithField("remote_pk", entry.Static).WithError(err).
					Warn("Failed to establish session.")
			} else {
				// Reset backoff on successful session establishment.
				ce.bo = ce.initBO
				if pinned {
					ce.pinnedFailures.Store(0)
				}
				// Start the loops at the first session, since the for loop may park on errCh once enough
				// sessions exist, so later code never runs.
				updateEntryLoopOnce.Do(func() { go ce.updateClientEntryLoop(cancellabelCtx, ce.done, ce.conf.ClientType) })
				pingLoopOnce.Do(func() { go ce.pingSessionsLoop(cancellabelCtx) })
				porterReapLoopOnce.Do(func() { go ce.porterReapLoop(cancellabelCtx) })
				reapLoopOnce.Do(func() { go ce.reapIdleSessionsLoop(cancellabelCtx) })
				if ce.MinSessions() == 0 {
					reconnectLoopOnce.Do(func() { go ce.reconnectLoop(cancellabelCtx) })
				}
			}
		}

		// Also start the loops after the for loop, in case every entry failed. sync.Once makes this
		// safe.
		updateEntryLoopOnce.Do(func() { go ce.updateClientEntryLoop(cancellabelCtx, ce.done, ce.conf.ClientType) })
		pingLoopOnce.Do(func() { go ce.pingSessionsLoop(cancellabelCtx) })
		porterReapLoopOnce.Do(func() { go ce.porterReapLoop(cancellabelCtx) })
		reapLoopOnce.Do(func() { go ce.reapIdleSessionsLoop(cancellabelCtx) })
		// When MinSessions is 0 (connect to all), start a reconnect loop that
		// aggressively retries connecting to servers we failed to reach on the first pass.
		if ce.MinSessions() == 0 {
			reconnectLoopOnce.Do(func() { go ce.reconnectLoop(cancellabelCtx) })
		}

		// We dial all servers and wait for error or done signal.
		select {
		case <-ce.done:
			return
		case err := <-ce.errCh:
			ce.log.WithError(err).Debug("Session stopped.")
			if isClosed(ce.done) {
				return
			}
		case <-setupNodeTicker.C:
			continue
		}
	}
}

// Ready returns a chan which blocks until the client has at least one delegated server and has an entry in the
// dmsg discovery.
func (ce *Client) Ready() <-chan struct{} {
	return ce.ready
}

// PinnedFailureCount returns consecutive failed passes while pinned by "dmsgServer",
// reset on success. Startup uses it to bound the wait.
func (ce *Client) PinnedFailureCount() int64 {
	return ce.pinnedFailures.Load()
}

func (ce *Client) discoverServers(ctx context.Context, all bool) (entries []*disc.Entry, err error) {
	if ce.conf.OnlyServers != nil {
		return slices.Clone(ce.conf.OnlyServers), nil
	}
	err = netutil.NewDefaultRetrier(ce.log).Do(ctx, func() error {
		if all {
			entries, err = ce.primaryDiscovery().AllServers(ctx)
		} else {
			entries, err = ce.primaryDiscovery().AvailableServers(ctx)
		}
		return err
	})
	// A discovery can list a key whose entry has no server half; dialing it
	// would dereference a nil Server.
	usable := entries[:0]
	for _, e := range entries {
		if e != nil && e.Server != nil {
			usable = append(usable, e)
		}
	}
	return usable, err
}

// Close closes the dmsg client entity and waits for background goroutines to finish.
func (ce *Client) Close() error {
	if ce == nil {
		return nil
	}
	var err error
	ce.once.Do(func() {
		close(ce.done)

		ce.sesMx.Lock()
		close(ce.errCh)
		ce.sesMx.Unlock()

		ce.sessionsMx.Lock()
		// Mark closed first so a concurrent dialSession bails without wg.Add (see Client.closed).
		ce.closed = true
		for _, dSes := range ce.sessions {
			ce.log.
				WithError(dSes.Close()).
				Debug("Session closed.")
		}
		ce.sessions = make(map[cipher.PubKey]*SessionCommon)
		ce.log.Debug("All sessions closed.")
		ce.sessionsMx.Unlock()
		ce.closeRelaySessions()
		ce.porter.CloseAll(ce.log)
		ce.wg.Wait()
		// Short timeout, since discovery over the just-closed dmsg would otherwise hang forever.
		delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = ce.EntityCommon.delEntry(delCtx)
		delCancel()
	})
	return err
}

// AllSessions obtains all established sessions.
func (ce *Client) AllSessions() []ClientSession {
	return ce.allClientSessions(ce.porter)
}

// SetMinSessions updates the minimum session count at runtime.
// The reconnect loop will use the new value on its next iteration.
func (ce *Client) SetMinSessions(n int) {
	ce.sesMx.Lock()
	defer ce.sesMx.Unlock()
	ce.conf.MinSessions = n
}

// MinSessions returns the current minimum session count.
func (ce *Client) MinSessions() int {
	ce.sesMx.Lock()
	defer ce.sesMx.Unlock()
	return ce.conf.MinSessions
}

// PorterCount returns the number of reserved ephemeral ports.
func (ce *Client) PorterCount() int {
	return ce.porter.Count()
}

// ResetPorter frees all ephemeral ports, keeping listeners, to recover from exhaustion. It
// returns the number freed.
func (ce *Client) ResetPorter() int {
	return ce.porter.ResetEphemeral()
}

// PorterDiag reports what holds ephemeral ports, for diagnosing exhaustion.
func (ce *Client) PorterDiag() netutil.EphemeralDiagResult {
	return ce.porter.EphemeralDiag()
}

// SweepStalePorterEntries frees ephemeral ports older than maxAge and returns the count, as
// a safety net for leaked streams.
func (ce *Client) SweepStalePorterEntries(maxAge time.Duration) int {
	return ce.porter.SweepStaleEphemeral(maxAge)
}

// parkedCheckInterval is how often a satisfied serve loop checks that it still is.
var parkedCheckInterval = 15 * time.Second

// ForceReconnect closes all server sessions so they are re-dialed and the entry refreshed,
// for one-sided sessions. In-flight streams fail. Returns the count.
func (ce *Client) ForceReconnect() int {
	sessions := ce.allClientSessions(ce.porter)
	for _, ses := range sessions {
		_ = ses.Close() //nolint:errcheck,gosec
	}
	// Nudge an immediate discovery entry refresh so clients dialing
	// us stop seeing the now-closed sessions in our delegated list.
	ce.nudgeEntryUpdate()
	return len(sessions)
}

// ConnectToAllServersResult summarizes the result of a ConnectToAllServers call.
type ConnectToAllServersResult struct {
	Total            int                      // total servers found in discovery
	AlreadyConnected int                      // sessions already in place before the call
	NewlyConnected   int                      // sessions established by this call
	Failed           map[cipher.PubKey]string // server PK → error text for any that could not be connected
}

// ConnectToAllServers opens a session to every server in discovery once. It does not change
// MinSessions, so dropped sessions reconnect as usual.
func (ce *Client) ConnectToAllServers(ctx context.Context) (ConnectToAllServersResult, error) {
	result := ConnectToAllServersResult{Failed: make(map[cipher.PubKey]string)}

	entries, err := ce.discoverServers(ctx, true)
	if err != nil {
		return result, fmt.Errorf("dmsg disc AllServers: %w", err)
	}
	result.Total = len(entries)

	for _, entry := range entries {
		if isClosed(ce.done) {
			return result, nil
		}
		// Respect server type filter if one is configured.
		if ce.conf.ConnectedServersType == "official" && entry.Server.ServerType != "official" {
			continue
		}
		if ce.conf.ConnectedServersType == "community" && entry.Server.ServerType != "community" {
			continue
		}
		// Skip servers we already have a session with.
		if _, ok := ce.session(entry.Static); ok {
			result.AlreadyConnected++
			continue
		}
		if err := ce.EnsureSession(ctx, entry); err != nil {
			result.Failed[entry.Static] = err.Error()
			ce.log.WithField("server_pk", entry.Static).WithError(err).
				Debug("ConnectToAllServers: failed to establish session.")
			continue
		}
		result.NewlyConnected++
		ce.log.WithField("server_pk", entry.Static).Info("ConnectToAllServers: session established.")
	}
	return result, nil
}

// ConnectedServers returns the addresses of connected servers, without relay sessions.
// Deprecated: we can now obtain the remote TCP address of a session from the ClientSession struct directly.
func (ce *Client) ConnectedServers() []string {
	sessions := ce.allClientSessions(ce.porter)
	addrs := make([]string, 0, len(sessions))
	for _, s := range sessions {
		if s.carrier != CarrierSkynet {
			addrs = append(addrs, s.RemoteTCPAddr().String())
		}
	}
	return addrs
}

func (ce *Client) serveWait() {
	bo := ce.bo

	t := time.NewTimer(bo)
	defer t.Stop()

	newBO := time.Duration(float64(bo) * ce.factor)
	if ce.maxBO > 0 && newBO > ce.maxBO {
		newBO = ce.maxBO
	}
	ce.bo = newBO
	select {
	case <-t.C:
	case <-ce.done:
	}
}

func hasPK(pks []cipher.PubKey, pk cipher.PubKey) bool {
	return slices.Contains(pks, pk)
}

// Per-destination dial-failure backoff bounds (see Client.dialFail).
const (
	dialFailBackoffMin = 2 * time.Second
	dialFailBackoffMax = 60 * time.Second
)

// failureRecordsMax is the count at which records of past failures are cleared.
const failureRecordsMax = 1024

// dialFailState is one destination's failure-backoff record.
type dialFailState struct {
	until   time.Time     // fast-fail DialStream calls before this instant
	backoff time.Duration // next window length (doubles per failure, capped)
	lastErr error         // the error fast-failed calls return
}

// dialFailCheck reports whether dst is inside its failure-backoff window, and
// the error to fast-fail with.
func (ce *Client) dialFailCheck(dst Addr) (error, bool) {
	ce.dialFailMx.Lock()
	defer ce.dialFailMx.Unlock()
	for _, key := range []Addr{{PK: dst.PK}, dst} {
		if st, ok := ce.dialFail[key]; ok && !time.Now().After(st.until) {
			return st.lastErr, true
		}
	}
	return nil, false
}

// dialFailRecord notes a full DialStream failure for dst, doubling its backoff
// window up to the cap. A closed port blocks only itself.
func (ce *Client) dialFailRecord(dst Addr, err error) {
	ce.dialFailMx.Lock()
	defer ce.dialFailMx.Unlock()
	if ce.dialFail == nil {
		ce.dialFail = make(map[Addr]*dialFailState)
	}
	if len(ce.dialFail) >= failureRecordsMax {
		maps.DeleteFunc(ce.dialFail, func(_ Addr, st *dialFailState) bool { return time.Now().After(st.until) })
	}
	if errors.Is(err, ErrReqNoListener) {
		delete(ce.dialFail, Addr{PK: dst.PK})
	} else {
		dst.Port = 0
	}
	st, ok := ce.dialFail[dst]
	if !ok {
		st = &dialFailState{backoff: dialFailBackoffMin}
		ce.dialFail[dst] = st
	}
	st.until = time.Now().Add(st.backoff)
	st.lastErr = err
	if st.backoff *= 2; st.backoff > dialFailBackoffMax {
		st.backoff = dialFailBackoffMax
	}
}

// dialFailClear wipes dst's failure state on a successful dial.
func (ce *Client) dialFailClear(dst Addr) {
	ce.dialFailMx.Lock()
	delete(ce.dialFail, Addr{PK: dst.PK})
	delete(ce.dialFail, dst)
	ce.dialFailMx.Unlock()
}

// getCachedRoute returns the server PK that last successfully reached the given destination.
func (ce *Client) getCachedRoute(dst cipher.PubKey) (cipher.PubKey, bool) {
	ce.routeCacheMx.RLock()
	srvPK, ok := ce.routeCache[dst]
	ce.routeCacheMx.RUnlock()
	return srvPK, ok
}

// setCachedRoute records a successful route to a destination via a server.
func (ce *Client) setCachedRoute(dst, srvPK cipher.PubKey) {
	ce.routeCacheMx.Lock()
	ce.routeCache[dst] = srvPK
	ce.routeCacheMx.Unlock()
}

// evictCachedRoute removes a cached route on failure.
func (ce *Client) evictCachedRoute(dst cipher.PubKey) {
	ce.routeCacheMx.Lock()
	delete(ce.routeCache, dst)
	ce.routeCacheMx.Unlock()
}

// getCachedEntry returns a cached discovery entry if it exists and hasn't expired.
func (ce *Client) getCachedEntry(pk cipher.PubKey) (*disc.Entry, bool) {
	ce.entryCacheMx.RLock()
	cached, ok := ce.entryCache[pk]
	ce.entryCacheMx.RUnlock()
	if !ok || time.Since(cached.fetchedAt) > entryCacheTTL {
		return nil, false
	}
	return cached.entry, true
}

// getStaleEntry returns a cached entry up to maxAge old, expired or not.
func (ce *Client) getStaleEntry(pk cipher.PubKey, maxAge time.Duration) (*disc.Entry, bool) {
	ce.entryCacheMx.RLock()
	cached, ok := ce.entryCache[pk]
	ce.entryCacheMx.RUnlock()
	if !ok || cached.entry == nil || time.Since(cached.fetchedAt) > maxAge {
		return nil, false
	}
	return cached.entry, true
}

// setCachedEntry never overwrites a permanent (seeded) entry, since it would expire and
// DialStream's lookup would then recurse until stack overflow.
func (ce *Client) setCachedEntry(pk cipher.PubKey, entry *disc.Entry) {
	const permanentThreshold = 50 * 365 * 24 * time.Hour
	ce.entryCacheMx.Lock()
	defer ce.entryCacheMx.Unlock()
	if existing, ok := ce.entryCache[pk]; ok && time.Until(existing.fetchedAt) > permanentThreshold {
		return
	}
	ce.entryCache[pk] = entryCacheEntry{entry: entry, fetchedAt: time.Now()}
}

// resolveServerEntry returns a server entry from entryCache, else discovery, which avoids
// dmsgfirst recursion for seeded servers. A client entry is an error.

// lostSessionMaxRetries bounds re-dials of a dropped server. Two covers a restart or
// carrier hiccup.
const lostSessionMaxRetries = 2

// noteLostSession marks a dmsg server as recently dropped so the Serve loop
// prefers re-dialing it over moving to a different server.
func (ce *Client) noteLostSession(pk cipher.PubKey) {
	ce.lostSessionMx.Lock()
	defer ce.lostSessionMx.Unlock()
	if ce.lostSession == nil {
		ce.lostSession = make(map[cipher.PubKey]int)
	}
	if _, ok := ce.lostSession[pk]; !ok {
		ce.lostSession[pk] = 0
	}
}

// takeLostSession pops one recently-dropped server PK that still has re-dial
// budget, charging it an attempt. Entries past their budget are discarded.
func (ce *Client) takeLostSession() (cipher.PubKey, bool) {
	ce.lostSessionMx.Lock()
	defer ce.lostSessionMx.Unlock()
	for pk, attempts := range ce.lostSession {
		if attempts >= lostSessionMaxRetries {
			delete(ce.lostSession, pk)
			continue
		}
		ce.lostSession[pk] = attempts + 1
		return pk, true
	}
	return cipher.PubKey{}, false
}

func (ce *Client) clearLostSession(pk cipher.PubKey) {
	ce.lostSessionMx.Lock()
	defer ce.lostSessionMx.Unlock()
	delete(ce.lostSession, pk)
}

// redialLostSession reconnects a dropped server and reports success. It keeps the delegated
// set, so no entry update is needed (#4086).
func (ce *Client) redialLostSession(ctx context.Context) bool {
	pk, ok := ce.takeLostSession()
	if !ok {
		return false
	}
	if _, held := ce.session(pk); held {
		ce.clearLostSession(pk)
		return true
	}
	entry, err := ce.resolveServerEntry(ctx, pk)
	if err != nil || entry == nil || entry.Server == nil {
		ce.log.WithField("remote_pk", pk).WithError(err).
			Debug("Dropped server no longer resolvable; taking next candidate.")
		return false
	}
	if err := ce.EnsureSession(ctx, entry); err != nil {
		ce.log.WithField("remote_pk", pk).WithError(err).
			Debug("Re-dial of dropped server failed; taking next candidate.")
		return false
	}
	ce.clearLostSession(pk)
	ce.log.WithField("remote_pk", pk).
		Debug("Re-established session with the server that dropped; delegated servers unchanged.")
	return true
}

func (ce *Client) resolveServerEntry(ctx context.Context, srvPK cipher.PubKey) (*disc.Entry, error) {
	if entry, ok := ce.getCachedEntry(srvPK); ok && entry != nil && entry.Server != nil {
		return entry, nil
	}
	return getServerEntry(ctx, ce.primaryDiscovery(), srvPK)
}

// SeedEntryCache adds a never-expiring client entry, for direct-client deployment services.
// Set DelegatedServers to all known servers.
func (ce *Client) SeedEntryCache(pk cipher.PubKey, entry *disc.Entry) {
	ce.entryCacheMx.Lock()
	ce.entryCache[pk] = entryCacheEntry{
		entry:     entry,
		fetchedAt: time.Now().Add(100 * 365 * 24 * time.Hour), // effectively permanent
	}
	ce.entryCacheMx.Unlock()
}

// seededServerEntries returns the permanently seeded server entries, the fallback when
// discovery gives none. Permanent means fetchedAt > now+50 years.
func (ce *Client) seededServerEntries() []*disc.Entry {
	const permanentThreshold = 50 * 365 * 24 * time.Hour
	ce.entryCacheMx.RLock()
	defer ce.entryCacheMx.RUnlock()
	out := make([]*disc.Entry, 0, len(ce.entryCache))
	for _, cached := range ce.entryCache {
		if cached.entry == nil || cached.entry.Server == nil {
			continue
		}
		if time.Until(cached.fetchedAt) > permanentThreshold {
			out = append(out, cached.entry)
		}
	}
	return out
}

// DiscEntry returns a client entry with delegated servers, else an error. It does not dial,
// so it is a cheap pre-filter.
func (ce *Client) DiscEntry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error) {
	return getClientEntry(ctx, ce.primaryDiscovery(), pk)
}

// Probe reports whether pk answers a dial on port, then closes. Use it before costly work
// like route setup.
func (ce *Client) Probe(ctx context.Context, pk cipher.PubKey, port uint16) bool {
	return ce.ProbeErr(ctx, pk, port) == nil
}

// ProbeErr is Probe but returns the reason, so failures can be diagnosed.
func (ce *Client) ProbeErr(ctx context.Context, pk cipher.PubKey, port uint16) error {
	stream, err := ce.DialStream(ctx, Addr{PK: pk, Port: port})
	if err != nil {
		return err
	}
	_ = stream.Close() //nolint:errcheck
	return nil
}

// ProbeViaServer is Probe forced through serverPK, to diagnose per-server reachability.
func (ce *Client) ProbeViaServer(ctx context.Context, pk cipher.PubKey, port uint16, serverPK cipher.PubKey) bool {
	if _, err := ce.EnsureAndObtainSession(ctx, serverPK); err != nil {
		return false
	}
	session, ok := ce.Session(serverPK)
	if !ok {
		return false
	}
	stream, err := session.DialStream(ctx, Addr{PK: pk, Port: port})
	if err != nil {
		return false
	}
	_ = stream.Close() //nolint:errcheck
	return true
}

// reconnectLoop periodically connects to servers with no session, so MinSessions 0 clients
// keep sessions to all of them.
func (ce *Client) reconnectLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ce.done:
			return
		case <-ticker.C:
			if !ce.dialPaused.Load() {
				ce.reconnectMissing(ctx)
			}
		}
	}
}

func (ce *Client) reconnectMissing(ctx context.Context) {
	entries, err := ce.discoverServers(ctx, false)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if isClosed(ce.done) {
			return
		}
		// Skip servers we already have sessions with
		if _, ok := ce.session(entry.Static); ok {
			continue
		}
		// Filter by server type if configured
		if ce.conf.ConnectedServersType == "official" && entry.Server.ServerType != "official" {
			continue
		}
		if ce.conf.ConnectedServersType == "community" && entry.Server.ServerType != "community" {
			continue
		}
		ce.log.WithField("remote_pk", entry.Static).Debug("Reconnecting to missing server...")
		if err := ce.EnsureSession(ctx, entry); err != nil {
			ce.log.WithField("remote_pk", entry.Static).WithError(err).
				Debug("Reconnect failed, will retry next cycle.")
		} else {
			ce.log.WithField("remote_pk", entry.Static).Info("Reconnected to server.")
		}
	}
}

// pingSessionsLoop pings sessions every 60s for latency and dead-session detection, since
// yamux keepalive misses a server that dropped its view. Two failures close.
func (ce *Client) pingSessionsLoop(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	// Keyed on the SessionCommon pointer, so a reconnect resets the count.
	fails := make(map[*SessionCommon]int)

	// lastTick starts the window in which a session that read bytes counts as relaying.
	lastTick := time.Now()
	// Do an initial ping immediately.
	ce.pingSessions(fails, lastTick)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ce.done:
			return
		case <-ticker.C:
			since := lastTick
			lastTick = time.Now()
			ce.pingSessions(fails, since)
		}
	}
}

// pingDeadThreshold is the consecutive ping failures that close a session. 2 tolerates one
// hiccup.
const pingDeadThreshold = 2

// RelayedSince reports whether any session has read bytes since t. The visor's self-probe
// uses it so live traffic is not torn down.
func (ce *Client) RelayedSince(t time.Time) bool {
	ce.sessionsMx.Lock()
	defer ce.sessionsMx.Unlock()
	for _, ses := range ce.sessions {
		if ses.ReadSince(t) {
			return true
		}
	}
	return false
}

// reapDecision is what the ping loop does with a session whose liveness ping
// just failed.
type reapDecision int

const (
	_ reapDecision = iota
	// reapWait: under the threshold. Count it and look again next tick.
	reapWait
	// reapKeep: over the threshold, but the session is still relaying. New
	// dials should prefer another server; this one keeps its streams.
	reapKeep
	// reapClose: over the threshold and silent. Close it and re-dial.
	reapClose
)

// decideReap keeps a session with failing pings while relayingSince is true, since bytes
// arriving prove the server relays. Idle dead sessions still reap.
func decideReap(consecutiveFails int, relayingSince bool) reapDecision {
	if consecutiveFails < pingDeadThreshold {
		return reapWait
	}
	if relayingSince {
		return reapKeep
	}
	return reapClose
}

// pingSessions pings every session once. since bounds the traffic window used
// to spare a session from the reaper — see the close branch below.
func (ce *Client) pingSessions(fails map[*SessionCommon]int, since time.Time) {
	sessions := ce.allClientSessions(ce.porter)
	// Track which sessions are currently alive so we can prune the
	// fails map and avoid a slow leak as sessions churn.
	alive := make(map[*SessionCommon]struct{}, len(sessions))
	for _, ses := range sessions {
		key := ses.SessionCommon
		alive[key] = struct{}{}
		rtt, err := ses.Ping()
		if err != nil {
			fails[key]++
			key.pingFails.Store(int32(fails[key])) //nolint:gosec
			ce.log.WithError(err).
				WithField("server", ses.RemotePK()).
				WithField("consecutive_fails", fails[key]).
				Debug("Session ping failed")
			switch decideReap(fails[key], key.ReadSince(since)) {
			case reapKeep:
				// Warn only once at the crossing, to avoid a warning a minute about a working session.
				entry := ce.log.WithField("server", ses.RemotePK()).
					WithField("consecutive_fails", fails[key])
				if fails[key] == pingDeadThreshold {
					entry.Warn("Session ping failing but it is still relaying traffic; keeping it (new dials will prefer another server)")
				} else {
					entry.Debug("Session ping still failing; still relaying, still keeping it")
				}
			case reapClose:
				ce.log.WithField("server", ses.RemotePK()).
					WithField("consecutive_fails", fails[key]).
					Warn("Closing dead session (ping threshold exceeded); reconnect loop will re-dial")
				_ = ses.Close() //nolint:errcheck,gosec
				delete(fails, key)
			case reapWait:
			}
			continue
		}
		fails[key] = 0
		key.pingFails.Store(0)
		ses.SetLastPing(rtt)
		ce.log.WithField("server", ses.RemotePK()).WithField("rtt", rtt).
			Trace("Session ping measured")
	}
	// Prune fails entries for sessions that no longer exist (closed
	// and not yet re-added). Bounds the map at len(alive).
	for key := range fails {
		if _, ok := alive[key]; !ok {
			delete(fails, key)
		}
	}
}

// porterReapLoop frees ephemeral ports of streams whose session is gone, to bound leaks
// while sessions stay alive.
func (ce *Client) porterReapLoop(ctx context.Context) {
	const interval = 60 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ce.done:
			return
		case <-ticker.C:
			ce.reapOrphanPorts()
		}
	}
}

// reapIdleSessionsLoop closes streamless sessions beyond MinSessions, so on-demand ones do
// not pile up. Disabled when MinSessions is 0.
func (ce *Client) reapIdleSessionsLoop(ctx context.Context) {
	if ce.MinSessions() <= 0 {
		return
	}
	const interval = 60 * time.Second
	// idleChecksToReap is the consecutive streamless checks before reaping, so a brief gap does
	// not cull a session.
	const idleChecksToReap = 2
	idleStreak := make(map[cipher.PubKey]int)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ce.done:
			return
		case <-ticker.C:
			ce.reapExcessIdleSessions(idleStreak, idleChecksToReap)
		}
	}
}

// reapExcessIdleSessions closes the sessions pickIdleSessionsToReap chooses. Their serve
// goroutines then call delSession.
func (ce *Client) reapExcessIdleSessions(idleStreak map[cipher.PubKey]int, idleChecksToReap int) {
	min := ce.MinSessions()
	if min <= 0 {
		return
	}
	if ce.relayOnly && ce.hasRelaySession() {
		// A relay-only client with an attached relay keeps no server-session floor. The relay
		// session is never idle.
		min = 1
	}
	ce.sessionsMx.Lock()
	sessions := make(map[cipher.PubKey]*SessionCommon, len(ce.sessions))
	streams := make(map[cipher.PubKey]int, len(ce.sessions))
	for pk, ses := range ce.sessions {
		sessions[pk] = ses
		if ses.carrier == CarrierSkynet {
			// Never reaped, and it holds the floor only for a relay-only client.
			if ce.relayOnly {
				streams[pk] = -1
			}
			continue
		}
		streams[pk] = ses.NumStreams()
	}
	ce.sessionsMx.Unlock()

	for _, pk := range pickIdleSessionsToReap(streams, idleStreak, min, idleChecksToReap) {
		if ses := sessions[pk]; ses != nil {
			ce.log.WithField("remote_pk", pk.String()).
				Debug("reaping idle dmsg session (streamless, over min_sessions)")
			ses.markReaped()
			_ = ses.Close() //nolint:errcheck
		}
	}
}

// pickIdleSessionsToReap returns up to total-min sessions idle for idleChecksToReap checks,
// treating negative counts as busy. It mutates idleStreak.
func pickIdleSessionsToReap(streams, idleStreak map[cipher.PubKey]int, min, idleChecksToReap int) []cipher.PubKey {
	total := len(streams)
	var reap []cipher.PubKey
	for pk, n := range streams {
		if n == 0 {
			idleStreak[pk]++
			if idleStreak[pk] >= idleChecksToReap {
				reap = append(reap, pk)
			}
		} else {
			idleStreak[pk] = 0
		}
	}
	for pk := range idleStreak {
		if _, ok := streams[pk]; !ok {
			delete(idleStreak, pk)
		}
	}
	surplus := total - min
	if surplus <= 0 {
		return nil
	}
	if len(reap) > surplus {
		reap = reap[:surplus]
	}
	// Reset a reaped server's streak, so a re-dialed session gets the full grace.
	for _, pk := range reap {
		delete(idleStreak, pk)
	}
	return reap
}

// reapOrphanPorts closes ephemeral streams whose session is no longer live. Safe to run
// concurrently.
func (ce *Client) reapOrphanPorts() {
	// Snapshot the live session set.
	live := make(map[cipher.PubKey]*SessionCommon)
	ce.sessionsMx.Lock()
	maps.Copy(live, ce.sessions)
	ce.sessionsMx.Unlock()

	var toFree []*Stream
	ce.porter.RangePortValues(func(_ uint16, v any) bool {
		s, ok := v.(*Stream)
		if !ok || s == nil || s.ses == nil || s.ses.SessionCommon == nil {
			return true
		}
		pk := s.ses.RemotePK()
		// Reap if there is no session for this PK or it was replaced.
		if sc, ok := live[pk]; !ok || sc != s.ses.SessionCommon {
			toFree = append(toFree, s)
		}
		return true
	})

	if len(toFree) == 0 {
		return
	}
	for _, s := range toFree {
		s.closeMu.Lock()
		closeFn := s.close
		s.closeMu.Unlock()
		if closeFn != nil {
			closeFn()
		}
	}
	ce.log.WithField("count", len(toFree)).
		WithField("ports_reserved", ce.porter.Count()).
		Debug("Reaped orphaned ephemeral port reservations")
}

// ErrDialPaused is the answer to a server session dial while SetDialPaused
// is in force.
var ErrDialPaused = errors.New("dmsg: dialing server sessions is paused")

// SetDialPaused stops dialing server sessions while p is true. Existing sessions stay, but
// are not redialed if they drop.
func (ce *Client) SetDialPaused(p bool) {
	ce.dialPaused.Store(p)
}

// DialPaused reports whether SetDialPaused(true) is in force.
func (ce *Client) DialPaused() bool { return ce.dialPaused.Load() }

// SetRelayPaused makes the client refuse every new relayed stream while p is
// true, whatever dmsg.relay_max_streams allows.
func (ce *Client) SetRelayPaused(p bool) { ce.relayPaused.Store(p) }

// waitDialAllowed blocks while dialing is paused. False means the client
// closed.
func (ce *Client) waitDialAllowed() bool {
	for ce.dialPaused.Load() {
		select {
		case <-ce.done:
			return false
		case <-time.After(dialPausePoll):
		}
	}
	return !isClosed(ce.done)
}

// dialPausePoll is how soon a resumed client notices.
var dialPausePoll = time.Second
