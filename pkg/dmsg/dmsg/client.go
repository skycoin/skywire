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

// entryCacheTTL bounds how long a resolved discovery entry is reused
// before a fresh lookup. It MUST stay comfortably larger than the
// callers that re-resolve the same peers on a fixed cadence — most
// notably the dmsg-tracker (skyenv.DmsgTrackerUpdateInterval, 30s),
// which re-establishes trackers for the same handful of peers every
// cycle. When this TTL equalled that interval, every tracker cycle
// landed just after expiry → cache miss → a burst of concurrent
// dmsg-discovery dials for the same ~10 peers → contention →
// canceled/timed-out dials → "cannot connect to delegated server"
// (202) → HTTP fallback. Sizing the TTL to span many tracker cycles
// collapses those repeat lookups into one disc hit per peer per TTL,
// which is what lets the DMSG-primary path stay on dmsg instead of
// falling back to HTTP. Peer entries are stable (they change only on
// a dmsg-server reconnect), and a stale entry self-heals: DialStream's
// mesh phase reaches the peer via any shared server regardless of the
// cached delegated-server list.
const entryCacheTTL = 5 * time.Minute

// entryStaleMaxAge is how old a cached client entry may be and still be
// used when a fresh lookup FAILS. Past entryCacheTTL an entry is looked up
// again; if that lookup cannot reach discovery (it is itself a dmsg dial,
// and a browser tab that shares no server with discovery must open a new
// WebSocket session to one — which can hang), the entry that worked a few
// minutes ago is a far better answer than none: peer entries change only
// on a dmsg-server reconnect, and a wrong one fails the dial exactly as the
// failed lookup would have.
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

	// NoRegister disables publishing this client's own discovery entry.
	//
	// Registration and resolution are independent axes. Not registering does
	// NOT make a client undialable — anyone who knows (or is seeded with) the
	// servers it sits on can still reach it; it is only unresolvable by lookup.
	// Set it for a read-only consumer with a fixed set of destinations, or for a
	// deployment running without a discovery at all.
	//
	// The alternative it replaces was handing the client a discovery whose
	// writes silently succeed without publishing (direct.NewClient), which left
	// the client believing it had registered.
	NoRegister bool
	// RelayOnly makes a relay session (SetRelayPeers, the skynet carrier) the
	// only session this client holds while one is attached: the serve loop is
	// satisfied by it, the idle reaper trims server sessions to it, and with no
	// server session there is nothing to publish — the discovery entry is
	// deleted. With no relay attached the client behaves as any other: it holds
	// MinSessions server sessions and publishes an entry naming them. A browser
	// visor sets it: attached to its host it rides the relay; off the host's
	// LAN it falls back to servers over wss and is reachable over dmsg.
	RelayOnly            bool
	Callbacks            *ClientCallbacks
	ClientType           string
	ConnectedServersType string
	Protocol             string

	// OnlyServers, when not nil, is the complete list of dmsg servers this
	// client dials, at the addresses given here. The discovery is not asked for
	// servers, and a destination delegated elsewhere is reached through these.
	OnlyServers []*disc.Entry

	// Carriers is the ordered preference of dmsg CARRIERS — how this client
	// reaches a dmsg server — by name: "tcp", "ws", "wt", "quic". The first
	// listed carrier the server advertises is dialed (falling back to TCP on dial
	// failure). The carrier is transparent above the session: every dmsg stream is
	// the same Noise+yamux regardless, so this only affects how bytes reach the
	// rendezvous server. Empty (the native default) = QUIC when the server
	// advertises it, else TCP — raw sockets are strictly better for native
	// clients. It exists for restrictive networks (e.g. only 443/HTTPS egress →
	// ["wt"] or ["ws"]) and is set to ["ws"] in the js/wasm build, which has no
	// raw socket. Unknown names are ignored.
	Carriers []string

	// SkipSelfServer, when true, makes the serve loop skip any discovered
	// server entry whose PK equals this client's own PK. It exists for the
	// visor that runs a dmsg SERVER in-process under the same PK: without
	// this the client would try to open a transit session to itself. Default
	// false — the standalone dmsg-server's transit client relies on reaching
	// its own PK (see self_session_test.go), so only the co-resident-server
	// visor sets it.
	SkipSelfServer bool

	// SessionDialer dials the byte pipe to a server whose advertised address
	// names a carrier this client has no native dial for — today the skynet
	// carrier: a "skynet://<pk>:<port>" address is a dmsg relay run by a visor
	// (see Client.AcceptRelaySession) reached over a skywire route. The conn it
	// returns is wrapped in the same Noise+yamux session as every other
	// carrier; the pipe is invisible above it. nil leaves such servers
	// undialable (the seeded entry is skipped with an error, like a browser
	// meeting a tcp-only server).
	SessionDialer SessionDialer

	// MaxRelayedStreams bounds the concurrent streams this client relays for
	// sessions accepted through AcceptRelaySession. 0 (the default) refuses
	// every relayed stream: a client is not a relay unless configured as one.
	MaxRelayedStreams int
}

// Carrier names for Config.Carriers.
const (
	CarrierTCP  = "tcp"
	CarrierWS   = "ws"
	CarrierWT   = "wt"
	CarrierQUIC = "quic"

	// CarrierSkynet is the skynet carrier: the session rides a skywire route to
	// a visor acting as a dmsg relay (not a discovery-registered server). It is
	// selected by the server entry's address, never by Config.Carriers, and
	// dialed through Config.SessionDialer.
	CarrierSkynet = "skynet"
)

// SessionDialer dials the byte pipe for a session over a carrier the client
// cannot dial natively (Config.SessionDialer). network is the carrier name
// (CarrierSkynet) and addr the server entry's advertised address.
type SessionDialer func(ctx context.Context, network, addr string) (net.Conn, error)

// SkynetScheme prefixes the advertised address of a dmsg relay reachable over a
// skywire route: "skynet://<relay pk>:<dmsg port>". See SkynetAddr.
const SkynetScheme = "skynet://"

// SkynetAddr renders the advertised address of a dmsg relay listening on the
// given dmsg port of the visor pk. A server entry carrying it is dialed over the
// skynet carrier.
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
	// A client that leaves UpdateInterval unset gets the CLIENT default, not
	// EntityCommon.init's zero-value fallback. That fallback is
	// DefaultUpdateInterval (1 min), which is the SERVER's cadence — a server
	// republishes often because its AvailableSessions changes with every
	// client connect/disconnect. A client's entry only carries its delegated
	// servers, which on a settled client never change, so it is meant to
	// refresh five times more slowly (DefaultConfig, below).
	//
	// Almost nobody constructs a client through DefaultConfig: eleven of the
	// fifteen call sites in this repo build a Config literal with just
	// MinSessions and were therefore republishing every 60s instead of every
	// 5m. That is a signed GET+PUT to dmsg-discovery over a fresh dmsg stream
	// per tick — the periodic update is never short-circuited, since the
	// SamePubKeys guard in updateClientEntry only suppresses nudge-driven
	// updates and the due timer always makes `due` true. Defaulting here
	// rather than in each caller is what keeps the next literal from
	// reintroducing it.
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

	// dialFail backs off repeated DialStream failures per DESTINATION. When a
	// destination is persistently unreachable (its delegated server refuses —
	// dmsg error 202), every periodic caller (discovery updates, trackers)
	// otherwise re-pays the full dial ladder each tick — up to 16 existing-
	// session stream attempts plus 2 brand-new noise handshakes — which pegged
	// a browser core at ~92% (measured: ~12.6 goroutines/s created for 44
	// minutes straight in a wasm visor whose dmsgd path had wedged). Within
	// the backoff window DialStream fast-fails with the recorded error; any
	// success clears the state. Lazily initialized.
	dialFail   map[Addr]*dialFailState // Port 0 stands for every port
	dialFailMx sync.Mutex

	// carrierFailAt records, per dmsg-server PK, the time of the last carrier
	// convergence re-dial that landed on a less-preferred carrier or failed
	// (see ConvergeCarriers). A server whose preferred endpoint is unreachable
	// (e.g. a UDP-blocked WT/QUIC H3 listener) would otherwise be re-dialed
	// every converge tick; backing off keeps the session on its working carrier
	// instead of thrashing. Lazily initialized.
	carrierFailAt map[cipher.PubKey]time.Time
	// carrierLastErr records, per server PK, the reason the last convergence
	// attempt didn't reach the preferred carrier (surfaced by SessionCarriers /
	// the `dmsg converge` CLI for diagnostics). Guarded by carrierFailMx.
	carrierLastErr map[cipher.PubKey]string
	carrierFailMx  sync.Mutex

	// lostSession records dmsg-server PKs whose session just dropped, with the
	// number of re-dial attempts spent on each. When the Serve loop wakes on
	// errCh it re-dials the server it just lost BEFORE advancing to an arbitrary
	// next candidate. Reconnecting to the same server leaves
	// Client.DelegatedServers unchanged, so updateClientEntry's SamePubKeys
	// check short-circuits and no discovery write happens; moving to a different
	// server forces a PutEntry. At fleet scale that difference is the bulk of
	// the discovery's entry-update load (#4086). Bounded by
	// lostSessionMaxRetries so a genuinely dead server is abandoned rather than
	// retried forever. Lazily initialized.
	lostSession   map[cipher.PubKey]int
	lostSessionMx sync.Mutex

	// dialFlight coalesces concurrent session establishment per dmsg-server
	// PK: at most ONE dial to a given server is in flight, and everyone else
	// waiting on it gets that dial's result. See dialSessionOnce for why a
	// duplicate dial is destructive rather than merely wasteful. Lazily
	// initialized; guarded by dialFlightMx.
	dialFlight   map[cipher.PubKey]*sessionDialFlight
	dialFlightMx sync.Mutex

	// carrier convergence controls: convMx guards a runtime override of the
	// ordered carrier preference (nil = Config.Carriers) and a live-only
	// discovery client used to read a server's CURRENT WT/QUIC endpoints
	// (AddressWT/CertHashWT/AddressUDP). The default disc client (ce.dc) is a
	// static-seed-first fallback that shadows those rotating fields, so
	// convergence must resolve through a live lookup — set via SetLiveDiscovery.
	convMx           sync.RWMutex
	carriersOverride []string
	// quicStrikes counts consecutive QUIC sessions to a server that died young;
	// at quicShortSessionStrikes the server goes into quicBadUntil and is dialed
	// over TCP until the deadline. Guarded by convMx. See noteQUICShortSession.
	quicStrikes  map[cipher.PubKey]int
	quicBadUntil map[cipher.PubKey]time.Time
	liveDisc     disc.APIClient

	// entryResolvers are consulted before the discovery, in the order added by
	// AddEntryResolver. See EntryResolver for what belongs here and why it is a
	// per-deployment choice rather than a default.
	entryResolvers []EntryResolver

	// Lookup counters for diagnostics.
	LookupCacheHits    atomic.Int64 // resolved from entry cache
	LookupResolverHits atomic.Int64 // resolved from an injected EntryResolver
	LookupHTTPHits     atomic.Int64 // resolved from HTTP discovery
	LookupHTTPMisses   atomic.Int64 // HTTP discovery returned not found
	LookupStaleHits    atomic.Int64 // a failed lookup answered from an expired cached entry

	// pinnedFailures counts consecutive failed Serve-loop passes
	// while in pinned mode (--dmsg-server / ctx.Value("dmsgServer")
	// set). The visor polls PinnedFailureCount() during startup to
	// decide when to abort. Resets to zero on successful session.
	pinnedFailures atomic.Int64

	errCh chan error
	done  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup // tracks background goroutines for clean shutdown
	sesMx sync.Mutex

	// closed gates new session-serving goroutines once Close has begun.
	// Protected by EntityCommon.sessionsMx — set true at the start of
	// Close's critical section and checked in dialSession before
	// wg.Add(1). Without this gate, a dialSession running concurrently
	// with Close can race wg.Add against wg.Wait (the race detector
	// flags this in TestEnv): Close.wg.Wait returns with the counter
	// at zero just as dialSession is about to wg.Add(1), leaving a
	// serve-goroutine un-waited-on. Holding sessionsMx around both
	// the closed-set in Close and the closed-check + Add in
	// dialSession provides the happens-before edge.
	closed bool

	// relaySessions are the server-role sessions this client accepted through
	// AcceptRelaySession, keyed by the attached peer's PK. Kept apart from
	// sessions (which are this client's sessions TO servers) so nothing that
	// walks sessions — entry publishing, dial phases, pings, the reaper —
	// mistakes an attached peer for a server. Guarded by relaySessionsMx.
	relaySessions   map[cipher.PubKey]*SessionCommon
	relaySessionsMx sync.Mutex

	// relayPeers are the peers the visor nominated as relays (SetRelayPeers),
	// relayPort the dmsg port their acceptors listen on, relayFailAt the
	// per-nominee backoff after a failed dial. Guarded by relayMx.
	relayPeers      map[cipher.PubKey]struct{}
	relayPort       uint16
	relayFailAt     map[cipher.PubKey]time.Time
	relayGen        uint64                      // bumped on every nomination change; the serve loop restarts its pass on a new value
	relayForwardBad map[dstPeer]time.Time       // relay side: peers that recently failed for a destination
	relayDialSkip   map[cipher.PubKey]time.Time // dialer side: destinations the relay recently failed to reach
	relayMx         sync.Mutex
}

// AddDiscovery registers an additional dmsg-discovery this client
// should publish its entry to. discPK, when set, identifies the
// discovery's own dmsg-server PK so the client can detect inbound
// sessions originated by this discovery (currently unused on the
// client side; reserved for symmetry with Server).
//
// Safe to call before or after Serve. Subsequent updateClientEntry
// iterations pick up the new endpoint automatically.
func (c *Client) AddDiscovery(client disc.APIClient, discPK cipher.PubKey) {
	c.addDiscovery(client, "", "", discPK)
}

// SetDiscoveryClients replaces the underlying disc.APIClient on each
// configured discovery endpoint, preserving PKs. Surplus clients are ignored.
// Used to upgrade plain HTTP clients to dmsgfirst-wrapped clients
// once an outbound dmsg.Client is available.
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
	// Relay acceptor hooks (see client_relay.go): a request arriving over an
	// accepted relay session is forwarded over this client's own server
	// sessions, and a destination that is itself attached to this relay is
	// reached directly.
	c.relaySessions = make(map[cipher.PubKey]*SessionCommon)
	c.EntityCommon.relaySessionLookup = c.relaySession
	c.EntityCommon.forwardSessionsFunc = c.relayForwardSessions
	c.EntityCommon.forwardedFunc = c.setCachedRoute
	c.EntityCommon.forwardFailedFunc = c.noteRelayForwardFailure

	// Init callback: on set session.
	c.EntityCommon.setSessionCallback = func(ctx context.Context) error {
		// The first session must update discovery before declaring
		// Ready so other modules can immediately dial through us; see
		// the wave of dmsghttp transport tests that fail with
		// "client entry in discovery has no delegated servers" if
		// Ready fires pre-publish. Subsequent sessions use the
		// debounced nudge path.
		select {
		case <-c.ready:
			// Already ready — nudge the update loop.
			c.nudgeEntryUpdate()
			return nil
		default:
		}
		// First-session path runs the publish on its OWN goroutine,
		// then waits up to entryUpdateAttemptTimeout for it to finish.
		// The publish bounds itself with the same per-attempt timeout
		// the entry loop uses (#3168). If it completes within the
		// window we close c.ready on its result; if the wait expires
		// we close c.ready anyway so the rest of the visor doesn't
		// deadlock on us, and the publish goroutine continues to
		// completion in the background (its own ctx will fire and
		// unblock the dmsg-HTTP stream via the transport's ctx
		// watcher). The updateClientEntryLoop handles further retries
		// with exponential backoff.
		//
		// Originally this called updateClientEntry SYNCHRONOUSLY here
		// with the unbounded session-dial ctx and closed c.ready only
		// on success. That blocked the session-add path forever if
		// the publish stalled — a dmsg-only deployment service
		// (#3157, #3168) whose only established session couldn't
		// reach the discovery PK saw the dmsg-HTTP transport get a
		// stream via DialStream phase 3, then req.Write/ReadResponse
		// hung on the stream's own deadlines (write: none, read:
		// StreamIdleTimeout = 2 min). The cascade:
		//   - first setSessionCallback blocks → dialSession never
		//     returns → Serve loop's EnsureSession chain freezes;
		//   - subsequent session callbacks (ready never closed) re-
		//     enter this default branch and block on
		//     httpClient.updateMux which the first call holds;
		//   - updateClientEntryLoop's runUpdate (with the #3168 30 s
		//     attempt timeout) ALSO blocks on updateMux because mutex
		//     acquisition does not honor context — so the loop's
		//     retry never fires either.
		// The result was a wedged service that logged "Updating
		// entry" once at startup and then went silent for hours.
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

	// A NoRegister client never posts an entry. A RelayOnly client posts one
	// only while it holds server sessions (initilizeClientEntry checks), and
	// deletes the stale one it left behind once it rides its relay.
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
			// pk@host:port form: skip discovery entirely. We have
			// everything dialSession needs (PK + TCP address) right
			// here, so don't burn an HTTP round-trip on dmsg-discovery
			// — that may be unreachable in the bootstrap scenarios
			// this mode exists for. A bad PK falls through to "No
			// entries found" and gets counted as a pinned failure.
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
				if err == context.Canceled || err == context.DeadlineExceeded {
					return
				}
				ce.pinnedFailures.Add(1)
				ce.serveWait()
				continue
			}

			// Strict pinning: keep only the requested server. If it's
			// not in discovery (typo, not registered, etc.), drop to
			// empty entries so the outer loop hits the "No entries
			// found" retry path instead of silently connecting to a
			// different server.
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
				if err == context.Canceled || err == context.DeadlineExceeded {
					return
				}
				ce.serveWait()
				continue
			}
		} else {
			// MinSessions == 0 means "connect to all servers". Use AllServers,
			// not AvailableServers: a server at/near capacity stops advertising
			// availability (drops out of available_servers) but still accepts
			// sessions, and a connect-all client must keep a session to EVERY
			// server so it can always rendezvous with a peer delegated to one
			// that has stopped advertising. MinSessions > 0 keeps the
			// availability-filtered list (only connect where there's room).
			entries, err = ce.discoverServers(cancellabelCtx, ce.conf.MinSessions == 0)
			if err != nil {
				ce.log.WithError(err).Warn("Failed to discover dmsg servers.")
				if err == context.Canceled || err == context.DeadlineExceeded {
					return
				}
				ce.serveWait()
				continue
			}
		}
		// Relay nominees (SetRelayPeers) are dialed FIRST: the visor chose them
		// for this client's dmsg traffic. They count as entries so a client with
		// no reachable server still attaches through its relay.
		var relays []*disc.Entry
		if !pinned {
			relays = ce.relayEntries()
		}
		if len(entries) == 0 && !pinned {
			// Fallback for dmsg-only deployments and fleet cold-starts:
			// when the disc.APIClient yields no entries (because the HTTP
			// discovery URL is empty -> no-op client, or because no
			// server has registered yet), use the server entries that
			// were pre-seeded into the entry cache from config. The
			// pinned paths above are deliberate fail-fast and must not
			// be silently routed to a different server, so the fallback
			// applies only to the unpinned default path.
			if seeded := ce.seededServerEntries(); len(seeded) > 0 {
				ce.log.WithField("count", len(seeded)).
					Debug("No entries from discovery; falling back to seeded servers from config.")
				entries = seeded
			}
		}
		if len(entries) == 0 && len(relays) == 0 {
			// Nothing to dial can mean two opposite things, and the loop used
			// to assume the bad one. relayEntries() lists nominees that still
			// NEED a session — it skips any nominee already connected — so an
			// ATTACHED client's list goes empty at the exact moment its attach
			// SUCCEEDS. With no servers in discovery either (an attached client
			// carries an empty direct discovery by design), this read as
			// "nothing to connect to" and warned + backed off, forever, while
			// the relay session was up and carrying traffic. Observed live: a
			// `dmsg web --attach` serving correctly logged "No entries found"
			// eleven times in ten minutes.
			//
			// A satisfied client rests the same way it does when it DOES have
			// entries (the select further down): block until a session drops,
			// then re-enter and redial. That path is unreachable from here only
			// because it sits inside the per-entry loop.
			if ce.conf.MinSessions != 0 && ce.sessionsSatisfied() {
				select {
				case <-ce.done:
					return
				case err := <-ce.errCh:
					ce.log.WithError(err).Debug("Session stopped.")
					if isClosed(ce.done) {
						return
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
		// Order the servers by CAPACITY-WEIGHTED random selection. Each server
		// advertises AvailableSessions (its session capacity); we bias it earlier
		// in the list proportionally to that capacity, so clients spread across
		// servers in proportion to how much load each can take.
		//
		// A plain uniform shuffle (the previous behavior) sent every server an
		// equal share of clients regardless of capacity. With ~1100 clients and
		// server capacities varying from ~30 to ~2000, the low-capacity hosts
		// (small fd-limit VPSes) received far more clients than they could accept
		// and rejected the overflow with EOF, while high-capacity servers sat
		// underused — a chronic imbalance that made low-capacity servers (and any
		// client/service delegated only to them) intermittently unreachable.
		//
		// The per-item random key (Efraimidis-Spirakis A-Res: key = u^(1/w))
		// keeps the ordering randomized within the weighting, so simultaneously
		// starting clients still don't stampede the same server. A missing/zero
		// AvailableSessions falls back to weight 1 (uniform), matching the old
		// behavior for discoveries that don't populate the field.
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
				// A relay (nominee or seeded skynet entry) backed off after this
				// pass's list was built — a refusal only shows after the
				// handshake: do not re-dial it now.
				continue
			}

			// A visor running its own dmsg server in-process (same PK) must
			// not open a transit session to itself. Conditional: the
			// standalone server's transit client DOES reach its own PK, so
			// this is gated on SkipSelfServer (default false).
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
			if ce.conf.MinSessions != 0 && ce.sessionsSatisfied() {
				select {
				case <-ce.done:
					return
				case err := <-ce.errCh:
					ce.log.WithError(err).Debug("Session stopped.")
					if isClosed(ce.done) {
						return
					}
					if errors.Is(err, errRelayNominated) {
						// New nominees: rebuild the candidate list with them in
						// front. Walking on to the next server here would dial
						// every remaining server (sessionsSatisfied stays false
						// until a relay session exists) and never the relay.
						continue serve
					}
					// Prefer re-dialing the server we just lost. Reconnecting to
					// the SAME server leaves Client.DelegatedServers unchanged, so
					// no discovery entry update is triggered; advancing to the next
					// candidate changes the set and forces a PutEntry (#4086). Fall
					// through to the next candidate only when the re-dial fails.
					if ce.redialLostSession(cancellabelCtx) {
						continue
					}
				}
			}

			if err := ce.EnsureSession(cancellabelCtx, entry); err != nil {
				if err == context.Canceled || err == context.DeadlineExceeded {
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
				// Start the background loops the moment a session
				// exists. Pre-fix they were started AFTER the inner
				// for-loop iterated every seed entry — fine when
				// EnsureSession returned quickly, but the dial path
				// runs setSessionCallback synchronously and that
				// callback's first-session publish blocks for up to
				// entryUpdateAttemptTimeout (#3172). During that 30 s
				// window Phase 3 of the publish's own DialStream
				// recursively dials extra sessions, pushing
				// SessionCount past MinSessions. When EnsureSession
				// finally returns, the next iteration of THIS for
				// loop trips the
				//   if MinSessions != 0 && SessionCount() >= MinSessions
				// guard and parks on <-errCh — for the rest of the
				// process's life if sessions are stable. The for loop
				// then never completes its iteration and the lines
				// below (updateClientEntryLoop start) never run, so
				// the entry-publish retry loop never starts and the
				// service stays unregistered until the very first
				// session dies. Idempotent via sync.Once so duplicate
				// triggers across entries are a no-op.
				updateEntryLoopOnce.Do(func() { go ce.updateClientEntryLoop(cancellabelCtx, ce.done, ce.conf.ClientType) })
				pingLoopOnce.Do(func() { go ce.pingSessionsLoop(cancellabelCtx) })
				porterReapLoopOnce.Do(func() { go ce.porterReapLoop(cancellabelCtx) })
				reapLoopOnce.Do(func() { go ce.reapIdleSessionsLoop(cancellabelCtx) })
				if ce.conf.MinSessions == 0 {
					reconnectLoopOnce.Do(func() { go ce.reconnectLoop(cancellabelCtx) })
				}
			}
		}

		// Defensive: also start loops post-iteration in case the
		// inner for-loop drained without hitting the success branch
		// (everything failed, then the loop fell through to the
		// outer-select retry path). sync.Once makes this safe.
		updateEntryLoopOnce.Do(func() { go ce.updateClientEntryLoop(cancellabelCtx, ce.done, ce.conf.ClientType) })
		pingLoopOnce.Do(func() { go ce.pingSessionsLoop(cancellabelCtx) })
		porterReapLoopOnce.Do(func() { go ce.porterReapLoop(cancellabelCtx) })
		reapLoopOnce.Do(func() { go ce.reapIdleSessionsLoop(cancellabelCtx) })
		// When MinSessions is 0 (connect to all), start a reconnect loop that
		// aggressively retries connecting to servers we failed to reach on the first pass.
		if ce.conf.MinSessions == 0 {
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

// PinnedFailureCount returns the number of consecutive failed
// Serve-loop passes while the client is pinned to a single dmsg
// server via the "dmsgServer" context value. Reset to 0 whenever a
// session is successfully established. Callers (the visor's startup
// path) use this to bound how long the visor waits for a pinned
// server before aborting startup.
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
		// Mark closed before iterating so any concurrent dialSession
		// blocking on sessionsMx sees the closed flag and bails out
		// without doing wg.Add(1) (see Client.closed for the race).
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
		// Use a short timeout for discovery cleanup — if the discovery
		// server is accessed over dmsg (which we just closed), this
		// request would hang forever with context.Background().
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

// ResetPorter frees all ephemeral port reservations, recovering from
// port exhaustion. Well-known ports (listeners) are preserved.
// Returns the number of ports freed.
func (ce *Client) ResetPorter() int {
	return ce.porter.ResetEphemeral()
}

// PorterDiag returns detailed diagnostic information about ephemeral
// port reservations. This helps identify what is holding ports when
// the porter approaches exhaustion.
func (ce *Client) PorterDiag() netutil.EphemeralDiagResult {
	return ce.porter.EphemeralDiag()
}

// SweepStalePorterEntries closes and frees ephemeral port entries older
// than maxAge. Returns the number of entries swept. This is a safety net
// for streams that leak through the normal cleanup paths.
func (ce *Client) SweepStalePorterEntries(maxAge time.Duration) int {
	return ce.porter.SweepStaleEphemeral(maxAge)
}

// ForceReconnect closes every active server session. The reconnect loop
// (15 s cadence) and delSession → nudgeEntryUpdate path together will
// re-dial fresh sessions and refresh the discovery entry's
// delegated_servers list.
//
// This exists as a recovery hook for the visor's self-probe: when a
// visor's own listeners become unreachable through its existing
// sessions (typically a one-sided view — server has the session, we
// don't, or vice versa), nothing in steady-state detects it because
// our side thinks the session is fine. Closing and re-dialing clears
// the staleness.
//
// Returns the number of sessions that were torn down. Safe to call
// concurrently with normal operation; in-flight streams on the closed
// sessions will fail and the caller is expected to retry on a fresh
// session.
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

// ConnectToAllServers enumerates every server entry in dmsg discovery and
// ensures the client has an active session to each one. Useful as a
// one-shot "maximize connectivity now" action for visors that run
// route/transport setup nodes and need to reach arbitrary destinations
// without bouncing through phase-3 new-session dials.
//
// The client's configured MinSessions is NOT mutated — once a session
// dies, the normal reconnect behavior applies. Use SetSessionsCount
// (or restart the client with sessions_count: 0) if you want the
// "keep sessions to all servers" behavior to persist.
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

// ConnectedServers obtains the addresses of the dmsg servers the client is
// connected to, leaving out relay sessions (CarrierSkynet).
//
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

// setCachedEntry stores a discovery entry in the cache. Refuses to
// overwrite a permanent entry — those are seeded by SeedEntryCache
// for deployment service PKs (dmsg-discovery itself, address-resolver,
// etc.). Without this guard, a fresh-fetch refresh would clobber the
// seed's far-future timestamp with time.Now(), the entry would expire
// 30 seconds later (entryCacheTTL), and the next DialStream lookup
// for one of those PKs would recurse — disc.Entry fall-through goes
// through the dmsgfirst-wrapped client whose primary path calls
// DialStream(dmsgdiscPK), which cache-misses and asks disc.Entry
// again. Stack overflow within seconds.
//
// Permanent is detected by a fetchedAt > now+50years; SeedEntryCache
// uses now+100years so the threshold gives plenty of headroom.
func (ce *Client) setCachedEntry(pk cipher.PubKey, entry *disc.Entry) {
	const permanentThreshold = 50 * 365 * 24 * time.Hour
	ce.entryCacheMx.Lock()
	defer ce.entryCacheMx.Unlock()
	if existing, ok := ce.entryCache[pk]; ok && time.Until(existing.fetchedAt) > permanentThreshold {
		return
	}
	ce.entryCache[pk] = entryCacheEntry{entry: entry, fetchedAt: time.Now()}
}

// resolveServerEntry returns the discovery entry for the given dmsg
// server PK, consulting the local entryCache first and only falling
// through to the disc.APIClient (potentially a dmsgfirst-wrapped client
// whose primary path dials over DMSG and would land back here) on a
// cache miss. Configured bootstrap servers are pre-seeded by
// dmsgc.New, so the common dial-session path never reaches the fall-
// through and the dmsgfirst recursion never has a chance to run.
//
// The returned entry is validated to be a server entry — a client
// entry would mean someone passed a non-server PK as srvPK, which is
// a programming error in the caller and we want to surface it the
// same way the bare disc lookup did.

// lostSessionMaxRetries bounds how many times the Serve loop re-dials a server
// whose session dropped before giving up and taking the next candidate. Two
// attempts covers a server restart or a transient carrier hiccup without
// pinning the client to a host that is genuinely gone.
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

// redialLostSession re-establishes a session with a server whose session
// recently dropped, and reports whether one was restored. A restored session
// keeps the client's delegated-server set identical, which is what avoids the
// discovery entry update (#4086).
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

// SeedEntryCache injects a client entry into the discovery cache so that
// DialStream can find the destination without querying the HTTP discovery.
// This is used for deployment services that run as direct DMSG clients
// (they don't register in the public discovery). The caller should set
// entry.Client.DelegatedServers to all known DMSG server PKs so that
// DialStream can try each connected server.
//
// Seeded entries never expire (timestamp set far in the future).
func (ce *Client) SeedEntryCache(pk cipher.PubKey, entry *disc.Entry) {
	ce.entryCacheMx.Lock()
	ce.entryCache[pk] = entryCacheEntry{
		entry:     entry,
		fetchedAt: time.Now().Add(100 * 365 * 24 * time.Hour), // effectively permanent
	}
	ce.entryCacheMx.Unlock()
}

// seededServerEntries returns all server-type discovery entries that have
// been permanently seeded into the entry cache (via SeedEntryCache, typically
// from the dmsgc config's `servers` list). Used by the main Serve loop as
// a fallback when the disc.APIClient cannot supply discovery results — e.g.
// in dmsg-only deployments where the HTTP discovery URL is empty and the
// no-op discovery client returns nil for AvailableServers/AllServers,
// or during a fleet-wide cold-start when no servers have registered yet
// but the configured embedded set is known.
//
// Permanent is detected by a fetchedAt > now+50years; SeedEntryCache uses
// now+100years so the threshold gives plenty of headroom. The returned
// slice is safe to iterate without holding the lock.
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

// DiscEntry looks up a PK in dmsg-discovery and returns the entry if it
// exists as a client with at least one delegated server. Returns an error
// if the PK is not found, is a server entry, or has no delegated servers.
// This is a lightweight check that does NOT dial — useful to pre-filter
// before expensive dial attempts.
func (ce *Client) DiscEntry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error) {
	return getClientEntry(ctx, ce.primaryDiscovery(), pk)
}

// Probe checks whether a remote dmsg client is reachable by performing a
// lightweight DialStream to the specified port and immediately closing.
// On the remote side, the stream is accepted and the noise handshake
// completes — confirming end-to-end DMSG reachability. The remote's
// application-level handler (e.g. router.serveSetup on port 136) will
// typically close the stream quickly (untrusted PK), but that's fine:
// the dial success is all we need.
//
// This is useful as a pre-flight check before expensive operations like
// route setup: if Probe fails, the destination is unreachable and there
// is no point attempting a full route setup that will time out.
func (ce *Client) Probe(ctx context.Context, pk cipher.PubKey, port uint16) bool {
	return ce.ProbeErr(ctx, pk, port) == nil
}

// ProbeErr is Probe with the reason kept. Probe answers only "reachable or
// not", which makes an unreachable result undiagnosable: the caller cannot
// tell a destination with no listener on that port from one whose dmsg
// server stopped listening from a dial that ran out of budget. Every one of
// those reads as a bare "no" in `skywire cli dmsg probe`'s output, whose
// ERROR column was consequently always empty.
func (ce *Client) ProbeErr(ctx context.Context, pk cipher.PubKey, port uint16) error {
	stream, err := ce.DialStream(ctx, Addr{PK: pk, Port: port})
	if err != nil {
		return err
	}
	_ = stream.Close() //nolint:errcheck
	return nil
}

// ProbeViaServer is like Probe but forces the stream through a specific
// dmsg server (serverPK), so it tests reachability of pk:port VIA that
// server rather than via whichever delegated/shared server DialStream
// would otherwise pick. Useful for per-server reachability diagnosis
// ("is pk reachable through server X but not server Y?"). It ensures a
// session to serverPK first, then dials the target through that session.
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

// reconnectLoop periodically discovers all available servers and attempts to
// connect to any that don't have an active session. This ensures services using
// MinSessions=0 (connect to all) maintain sessions to all servers, even if some
// were unavailable during initial startup.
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

// pingSessionsLoop periodically pings all sessions. Serves two jobs:
//
//  1. Latency measurement for server-selection in DialStream's
//     sortedDelegatedSessions / sortedMeshSessions.
//  2. Dead-session detection: yamux's own keepalive covers TCP-level
//     liveness but does NOT detect the case where our side of the
//     session is healthy but the dmsg server has torn down its view
//     (e.g. after a server restart or a forwarding-table hiccup).
//     An application-level ping round-trips through the session and
//     exposes this mismatch; 2 consecutive failures close the session
//     so the reconnect loop picks a fresh server and delSession's
//     nudge refreshes the discovery entry.
//
// Cadence: 60 s (down from 1 h, which was latency-only and useless
// for deadness detection). With ~6 sessions per visor the traffic is
// 6 round-trips/min — negligible.
func (ce *Client) pingSessionsLoop(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	// Per-session consecutive-failure counter. Keyed on the session's
	// SessionCommon pointer so reconnects (which create a fresh
	// SessionCommon) reset it naturally.
	fails := make(map[*SessionCommon]int)

	// lastTick is the start of the window each session's traffic is judged
	// over: a session that has read bytes since then is relaying, whatever
	// its ping says.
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

// pingDeadThreshold is the consecutive-ping-failure count at which we
// give up on a session and close it. Set to 2 so a single transient
// hiccup (packet loss, brief server blip) does not kill the session.
const pingDeadThreshold = 2

// RelayedSince reports whether ANY of this client's sessions has read bytes
// since t.
//
// The client-wide version of SessionCommon.ReadSince, for a caller deciding
// whether to tear every session down — the visor's self-probe does, and a
// visor with traffic moving is not the unreachable visor that recovery is
// for. See decideReap for the same rule applied per session.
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

// decideReap applies the rule, kept apart from the loop so it can be stated
// once and tested directly.
//
// relayingSince is whether any stream on the session has READ bytes since the
// last tick, and it is the half that was missing. The ping and the traffic
// answer different questions: the ping opens a NEW stream through the server
// and waits for the echo, so failing it means new streams are not getting
// through, while bytes arriving on the streams already open mean the server
// is relaying right now. The second is the stronger evidence — it is the
// server doing the thing rather than being asked whether it would — and the
// loop used to ignore it and close the session anyway, taking every stream on
// it down. A voice call that had run for a quarter of an hour at fifty
// packets a second each way died seventeen milliseconds after that close.
//
// An idle session reads nothing, so the genuinely dead session this was
// written for still reaps exactly as before.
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
				// Once, on the crossing. The condition can hold for as long
				// as the server cares to refuse new streams, and a warning a
				// minute about a session that is working is noise; the count
				// stays visible in `visor state` either way.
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

// porterReapLoop periodically walks the porter and frees ephemeral port
// entries for streams whose owning ClientSession is no longer in the
// client's sessions map. This is defense-in-depth against port leaks:
// ClientSession.Close() reaps on session death, but if a session stays
// alive for hours while individual streams leak (because
// rpc.Client.input() detects EOF but doesn't call codec.Close() on the
// remote end, so some caller paths don't explicitly free the port),
// nothing cleans them up. The reaper bounds the leak at the reap
// interval regardless of root cause.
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

// reapIdleSessionsLoop periodically closes sessions that are streamless and
// beyond MinSessions, so on-demand rendezvous sessions (opened by the dial path
// to reach a peer delegated to a server this client wasn't connected to, then
// kept alive forever by pingSessionsLoop) don't accumulate — the session count
// settles toward the configured minimum instead of drifting toward "all servers".
// Disabled when MinSessions == 0 (connect-to-all), where every session is
// intentional and reconnectLoop actively re-dials.
func (ce *Client) reapIdleSessionsLoop(ctx context.Context) {
	if ce.MinSessions() <= 0 {
		return
	}
	const interval = 60 * time.Second
	// A session must read as streamless for this many consecutive checks before
	// it's reaped, so a brief gap between requests (or a transient ping stream)
	// doesn't cull an in-use session.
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

// reapExcessIdleSessions snapshots the live sessions and their stream counts,
// asks pickIdleSessionsToReap which to close, and closes them. Closing a session
// unwinds its serve goroutine, which calls delSession to drop it from the map.
func (ce *Client) reapExcessIdleSessions(idleStreak map[cipher.PubKey]int, idleChecksToReap int) {
	min := ce.MinSessions()
	if min <= 0 {
		return
	}
	if ce.relayOnly && ce.hasRelaySession() {
		// A relay-only client with a relay attached keeps no server-session
		// floor: the relay carries its dmsg; servers are dialed on demand and
		// reaped when idle. The relay session itself is never idle (see below).
		min = 1
	}
	ce.sessionsMx.Lock()
	sessions := make(map[cipher.PubKey]*SessionCommon, len(ce.sessions))
	streams := make(map[cipher.PubKey]int, len(ce.sessions))
	for pk, ses := range ce.sessions {
		sessions[pk] = ses
		if ses.carrier == CarrierSkynet {
			// A relay session counts toward the floor but is never reaped: it is
			// the path the visor chose, idle or not.
			streams[pk] = -1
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

// pickIdleSessionsToReap decides which sessions to close given each session's
// open-stream count (0 = idle; a negative "unknown" count — e.g. quic — is
// treated as busy). It advances the per-session idle streak, prunes streaks for
// sessions that have vanished, and returns up to (total - min) sessions that have
// read as streamless for at least idleChecksToReap consecutive calls — so it
// never takes the count below the MinSessions floor and never reaps an in-use
// session. Pure over its inputs (it mutates idleStreak) so the policy is unit
// testable without real sessions.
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
	// A reaped server starts over: if a later DialStream re-dials it, the new
	// session gets the full idle grace rather than inheriting a streak that
	// would reap it on its first check.
	for _, pk := range reap {
		delete(idleStreak, pk)
	}
	return reap
}

// reapOrphanPorts walks the porter and calls the close function for any
// ephemeral-port stream whose owning session is no longer live (not in
// the client's sessions map under the same PK). Safe to call concurrently
// with normal operation — makePortFreer uses sync.Once.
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
		// If no session exists for this remote PK, or the live session
		// is a different SessionCommon pointer (session was replaced),
		// reap the stream.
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

// SetDialPaused stops the client dialing server sessions while p is true,
// from the serve loop and for a stream alike. Sessions already up stay up
// and are not redialed when they drop. False resumes dialing.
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
