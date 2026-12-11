// Package dmsg pkg/dmsg/dmsg/entity_common.go c1-net-dmsg
package dmsg

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// discoveryEndpoint represents one dmsg-discovery the entity registers
// with. AdvertisedAddr applies to servers only — clients pass empty.
// When non-empty, AdvertisedAddr overrides the addr passed to
// updateServerEntryLoop for THIS discovery only, supporting the
// "advertise LAN to local-disc, advertise public IP to internet-disc"
// pattern. PK, when set, identifies the discovery's own dmsg-server
// PK so the entity can recognize an inbound session as originating
// from that discovery and trigger an immediate registration push.
type discoveryEndpoint struct {
	Client           disc.APIClient
	AdvertisedAddr   string
	AdvertisedAddrV6 string
	PK               cipher.PubKey
}

// EntityCommon contains the common fields and methods for server and client entities.
type EntityCommon struct {
	// relay counts the streams this entity bridged and the bytes they carried.
	relay relayCounters

	lastUpdate atomic.Int64 // Timestamp (in unix seconds) of last update.

	// lastInbound is the time a remote-initiated stream was last accepted on any
	// of this entity's listeners, as unix nanoseconds. atomic.Int64 rather than a
	// bare int64 because it carries its own alignment guarantee — this repo ships
	// armv7, where a misaligned 64-bit atomic panics at runtime.
	lastInbound atomic.Int64

	pk cipher.PubKey
	sk cipher.SecKey
	// dc is the primary discovery — kept as a separate field for
	// backward compatibility with constructors and zero-value behavior.
	// Equivalent to discoveries[0].Client when discoveries is non-empty.
	dc disc.APIClient
	// discoveries holds the primary plus any additional dmsg-discoveries
	// the entity registers with. The primary is always discoveries[0]
	// (mirror of c.dc) when discoveries is non-empty. Extra discoveries
	// are appended via addDiscovery; ordering is preserved so callers
	// can control which is "first" for read fallback.
	discoveries   []*discoveryEndpoint
	discoveriesMx sync.RWMutex

	sessions   map[cipher.PubKey]*SessionCommon
	sessionsMx *sync.Mutex

	updateInterval time.Duration // Minimum duration between discovery entry updates.

	// noRegister disables publishing this entity's own discovery entry.
	//
	// Resolution and registration are INDEPENDENT: a client that does not
	// register can still resolve peers (from seeded entries or a discovery
	// lookup) and can still be dialed by anyone who knows which servers it is
	// on. It is only unresolvable BY LOOKUP. Set it for a read-only consumer
	// with a fixed set of destinations, or for a deployment with no discovery
	// at all; leave it clear for anything that must be findable by public key.
	noRegister bool
	// relayOnly: see Config.RelayOnly — publish only while server sessions exist.
	relayOnly bool

	// serverVersion, when non-empty, overrides the disc.Entry.Version a dmsg
	// SERVER advertises (default "0.0.1") with its real build version. Set once
	// from ServerConfig.Version in NewServer; read-only afterward. Empty for
	// clients and for servers that don't set it (keeps "0.0.1").
	serverVersion string

	// advertisedMx guards the advertised{UDP,WS,WT}Addr / advertisedWTCertHash
	// fields below. They are written by the Serve{QUIC,WS,WebTransport}
	// goroutines, which start after Serve's entry-update loop is already reading
	// them, so the accesses must be synchronized.
	advertisedMx sync.RWMutex

	// advertisedUDPAddr is the QUIC (UDP) endpoint a server also listens on,
	// set by Server.ServeQUIC. When non-empty, the discovery entry carries
	// Server.AddressUDP + Protocol="quic" so QUIC-capable clients dial QUIC
	// (#2607 dmsg-over-QUIC). Empty for clients and TCP-only servers.
	advertisedUDPAddr string

	// advertisedWSAddr is the WebSocket endpoint a server also listens on, set
	// by Server.ServeWS. When non-empty, the discovery entry carries
	// Server.AddressWS (a full ws:// or wss:// URL) so WS-only clients — chiefly
	// the js/wasm build — can reach this server. Orthogonal to Protocol: WS
	// runs the same Noise+yamux stack as TCP. Empty for clients and servers
	// without a WS listener.
	advertisedWSAddr string

	// advertisedWTAddr / advertisedWTCertHash are the WebTransport (HTTP/3)
	// endpoint a server also listens on, set by Server.ServeWebTransport. When
	// non-empty, the discovery entry carries Server.AddressWT + CertHashWT (the
	// SHA-256 of the server's self-signed WT cert, hex) so a browser can dial by
	// bare IP with no CA — it pins CertHashWT in its WebTransport
	// serverCertificateHashes. Empty for clients and non-WT servers.
	advertisedWTAddr     string
	advertisedWTCertHash [32]byte
	advertisedWTNextHash [32]byte // the certificate after the next rotation

	// noListenerHits records inbound stream requests to ports this client has
	// no listener on (dmsg error 306). Bounded; surfaced via NoListenerHits.
	noListenerHits *portHitTracker

	log  logging.FieldLogger
	mlog *logging.MasterLogger

	setSessionCallback func(ctx context.Context) error
	delSessionCallback func(ctx context.Context) error

	// entryPublishHook, when set, is invoked with the freshly-registered
	// client entry after each successful discovery registration (the POST or
	// PUT that dmsg-discovery accepted). The visor uses it to mirror the
	// canonical entry onto a CXO feed (registration-over-CXO) so quiet
	// visors need not re-PUT over dmsg on a timer — each such PUT is a fresh
	// Noise+PQ handshake and those dominate dmsg-discovery CPU. The hook
	// receives the entry with its authoritative Sequence/Signature (PutEntry
	// mutates them in place), so a CXO subscriber can ingest it verbatim.
	// This package cannot import CXO (CXO imports dmsg — cycle), hence the
	// callback. Nil for servers and clients that do not opt in; fired at most
	// once per successful update, for the primary discovery only.
	entryPublishHook atomic.Pointer[EntryPublishFunc]

	// pqBinding is published in the client entry when set. pqBindingSent is
	// set once a publish carried it, so it forces at most one extra update.
	pqBinding     atomic.Pointer[pqbinding.Binding]
	pqBindingSent atomic.Bool
	// pqBindingRefusedHook is told when discovery refuses the binding.
	pqBindingRefusedHook atomic.Pointer[func(error)]

	// cxoKeepaliveHealthyFn, when set and returning true, means this CLIENT's
	// discovery entry is being kept alive over a healthy registration-over-CXO
	// feed (installed by the visor; see pkg/visor/init_registration_cxo.go).
	// While it reports healthy with the same epoch as the last HTTP update, the
	// periodic NO-CHANGE HTTP re-registration is skipped entirely: the feed's
	// heartbeat Roots refresh the entry's TTL at dmsg-discovery. A new epoch
	// (the subscription arrived on a new conn, e.g. dmsg-discovery restarted)
	// or an unhealthy feed makes the next tick re-register over HTTP.
	// Delegated-server CHANGES still publish immediately via the nudge path.
	// Nil on servers and on clients not publishing over CXO.
	cxoKeepaliveHealthyFn atomic.Pointer[CXOKeepaliveFunc]
	// lastUpdateEpoch is the keepalive epoch when lastUpdate was stamped.
	lastUpdateEpoch atomic.Uint64

	// peerSessionsFunc returns peer server sessions for mesh forwarding.
	// Only set on Server entities; nil for clients.
	peerSessionsFunc func() []*SessionCommon

	// forwardSessionsFunc is the CLIENT counterpart of peerSessionsFunc: a
	// client acting as a dmsg relay (Client.AcceptRelaySession) forwards a
	// request it cannot serve locally over its own server sessions, ordered
	// for the destination. nil on servers and on clients not relaying.
	forwardSessionsFunc func(dst cipher.PubKey) []*SessionCommon

	// relaySessionLookup finds a server-role session this client accepted
	// through AcceptRelaySession, so a destination that is itself attached to
	// this relay is bridged locally instead of forwarded. nil on servers.
	relaySessionLookup func(pk cipher.PubKey) (*SessionCommon, bool)
	// forwardedFunc, if set, is told which peer carried a relayed request to
	// dst, so the next request for dst can try that peer first.
	forwardedFunc func(dst, peer cipher.PubKey)
	// forwardFailedFunc, if set, is told which peer failed to carry a relayed
	// request to dst, so it is not the first tried next time.
	forwardFailedFunc func(dst, peer cipher.PubKey)

	// acceptPeerAnnouncements, peerAnnounceAllowedFunc and
	// promoteToPeerFunc support inbound peer announcements: a server
	// announcing itself as a forwardable peer over the link it dials out.
	// Set to true on all Server entities (peer relaying is always on).
	// peerAnnounceAllowedFunc bounds/allowlists who may be filed;
	// promoteToPeerFunc files the announced inbound session in the
	// server's peer set so the reverse path can forward client streams.
	acceptPeerAnnouncements bool
	peerAnnounceAllowedFunc func(remotePK cipher.PubKey) bool
	promoteToPeerFunc       func(remotePK cipher.PubKey, ses *SessionCommon)

	// maxRelayedStreams bounds concurrent streams this server relays on
	// behalf of a peer (a peer bridge, either direction); relayedStreams
	// is the live count (accessed atomically). Local client↔client
	// bridging on the same server is not counted. Set on Server entities.
	maxRelayedStreams int
	relayedStreams    atomic.Int64
	// relayPaused refuses every new relayed stream while set, whatever the cap.
	relayPaused  atomic.Bool
	relayShare   map[cipher.PubKey]int64
	relayShareMx sync.Mutex
	// relayRefused counts stream requests this entity turned away with
	// ErrRelayCapacityReached (308). An overload error with no counter is an
	// overload you first hear about from a user reporting an unreachable
	// service: the refusal is indistinguishable, at the dialer, from the
	// destination being down. libp2p's relay service exports rejections by
	// reason for the same purpose.
	relayRefused atomic.Int64

	// peerMiss holds destinations that every peer recently reported absent,
	// until the recorded instant (see peerMissTTL). forwardViaPeer refuses
	// them at once instead of opening a stream on every peer again.
	peerMiss   map[cipher.PubKey]time.Time
	peerMissMx sync.Mutex

	// acceptRelayedRequests admits a stream request over a CLIENT session
	// whose SrcAddr.PK is not the session's remote key (see
	// ServerConfig.AcceptRelayedRequests). Such a request is charged to the
	// relay slots above exactly like a peer bridge.
	acceptRelayedRequests bool

	// lastPushedSrvPKs is the set of delegated server PKs most recently
	// pushed to the dmsg discovery. It is used by updateClientEntry to
	// short-circuit redundant GET/PUT round-trips when nothing has
	// actually changed — the previous code issued a GET on every single
	// session add/remove even when the resulting delegated-servers list
	// was identical, which on production generated sustained hundreds of
	// MB/s of discovery traffic during reconnect storms. Protected by
	// pushedSrvPKsMx.
	lastPushedSrvPKs []cipher.PubKey
	pushedSrvPKsMx   sync.Mutex

	// dhtBootstrap indicates this entity runs a DHT full node.
	// Set by the DMSG server when enable_dht is true. Propagated
	// to the discovery entry so visors know which servers to use
	// for DHT bootstrap.
	dhtBootstrap bool

	// entryNudge signals that a session was added or removed and the
	// discovery entry should be updated. The update loop debounces
	// rapid signals (e.g., connecting to 6 servers at startup) into
	// a single batched update, matching the transport manager's
	// re-registration debounce pattern.
	entryNudge chan struct{}
	// entryUpdateSem serializes this entity's discovery read-modify-write so
	// two concurrent publishes cannot interleave. updateClientEntry does a GET
	// (Entry) then a PUT (PutEntry, sequence+1); the GET sits outside
	// httpClient.updateMux, so the startup publish, the loop tick and a session
	// nudge could each read the same sequence and have all but one rejected 422
	// "not old + 1" (#4086). Each rejected POST costs a full Noise handshake on
	// the discovery.
	//
	// Deliberately a channel, not a Mutex: acquisition must honor the caller's
	// context. A plain mutex here is what wedged services in #3157/#3168 — a
	// stuck PUT held it while every other caller blocked forever, their own
	// per-attempt timeouts useless because mutex acquisition ignores context.
	entryUpdateSem chan struct{}

	// geoLookup is set by Server.SetGeoLookup. Server-side IP-info
	// stream handler reads it; client entities leave it nil.
	geoLookup GeoLookupFunc
}

func (c *EntityCommon) init(pk cipher.PubKey, sk cipher.SecKey, dc disc.APIClient, log logging.FieldLogger, updateInterval time.Duration) {
	if updateInterval == 0 {
		updateInterval = DefaultUpdateInterval
	}
	c.pk = pk
	c.sk = sk
	c.dc = dc
	c.discoveries = []*discoveryEndpoint{{Client: dc}}
	c.sessions = make(map[cipher.PubKey]*SessionCommon)
	c.sessionsMx = new(sync.Mutex)
	c.updateInterval = updateInterval
	c.entryNudge = make(chan struct{}, 1)
	c.entryUpdateSem = make(chan struct{}, 1)
	c.noListenerHits = newPortHitTracker(defaultPortHitCap)
	c.log = log
}

// NoListenerHits returns a snapshot of inbound stream requests this client
// rejected because no listener was bound on the destination port (dmsg error
// 306), keyed by (source PK, destination port), most-recent first.
func (c *EntityCommon) NoListenerHits() []PortHit {
	return c.noListenerHits.snapshot()
}

// recordNoListenerHit notes one no-listener inbound request. Nil-safe.
func (c *EntityCommon) recordNoListenerHit(srcPK cipher.PubKey, dstPort uint16) {
	c.noListenerHits.record(srcPK, dstPort)
}

// addDiscovery appends an additional dmsg-discovery to register with.
// advertisedAddr, when non-empty, overrides the entity's default addr
// for this discovery (servers only — clients should pass empty).
// advertisedAddrV6, when non-empty, is the optional IPv6 endpoint
// counterpart to advertisedAddr — stored in disc.Server.AddressV6 on
// the next updateServerEntry tick. Empty preserves single-stack v4
// advertisement (the pre-#1525 default). pk, when non-zero, identifies
// the discovery's own dmsg-server PK so the entity can detect inbound
// sessions from this discovery.
//
// Safe to call after init/Serve has started — subsequent
// updateServerEntryLoop iterations will pick up the new endpoint.
func (c *EntityCommon) addDiscovery(client disc.APIClient, advertisedAddr, advertisedAddrV6 string, pk cipher.PubKey) {
	if client == nil {
		return
	}
	c.discoveriesMx.Lock()
	c.discoveries = append(c.discoveries, &discoveryEndpoint{
		Client:           client,
		AdvertisedAddr:   advertisedAddr,
		AdvertisedAddrV6: advertisedAddrV6,
		PK:               pk,
	})
	c.discoveriesMx.Unlock()
}

// setDiscoveryClients replaces the disc.APIClient on each existing
// endpoint, in-place. The lengths must match, otherwise the call is a
// no-op. Used to upgrade plain HTTP clients to dmsgfirst-wrapped
// clients once an outbound dmsg.Client is ready, without reordering
// or losing per-discovery advertised addresses / PKs.
func (c *EntityCommon) setDiscoveryClients(clients []disc.APIClient) {
	c.discoveriesMx.Lock()
	defer c.discoveriesMx.Unlock()
	if len(clients) != len(c.discoveries) {
		return
	}
	for i, cl := range clients {
		if cl != nil {
			c.discoveries[i].Client = cl
		}
	}
	if len(c.discoveries) > 0 {
		c.dc = c.discoveries[0].Client
	}
	// A new discovery client means the entry must be (re)published there, even if
	// the delegated-server set is unchanged. Clear the last-pushed snapshot so the
	// next updateClientEntry isn't short-circuited by the SamePubKeys guard, and
	// nudge the update loop. Without this, a client that swaps a bootstrap disc
	// client for the real one (the seeded browser path) connects but never
	// registers — the initial publish ran against the bootstrap client and marked
	// the (unchanged) server set as already-pushed.
	c.pushedSrvPKsMx.Lock()
	c.lastPushedSrvPKs = nil
	c.pushedSrvPKsMx.Unlock()
	c.nudgeEntryUpdate()
}

// snapshotDiscoveries returns a copy of the discovery list, safe for
// iteration outside the lock. The returned slice may be empty when
// init has not yet been called.
func (c *EntityCommon) snapshotDiscoveries() []*discoveryEndpoint {
	c.discoveriesMx.RLock()
	defer c.discoveriesMx.RUnlock()
	if len(c.discoveries) == 0 {
		return nil
	}
	out := make([]*discoveryEndpoint, len(c.discoveries))
	copy(out, c.discoveries)
	return out
}

// LocalPK returns the local public key of the entity.
func (c *EntityCommon) LocalPK() cipher.PubKey { return c.pk }

// LocalSK returns the local secret key of the entity.
func (c *EntityCommon) LocalSK() cipher.SecKey { return c.sk }

// markInbound records that a remote-initiated stream was just accepted. Passed to
// every Listener this entity creates; see Listener.onInbound.
func (c *EntityCommon) markInbound() { c.lastInbound.Store(time.Now().UnixNano()) }

// InboundSince reports whether any remote peer has opened a stream to this entity
// since t.
//
// This is positive, zero-cost evidence that the dmsg server is still forwarding
// inbound streams to us — the same property a self-dial through the server proves,
// established by a real remote rather than by talking to ourselves. A caller that
// would otherwise probe its own reachability on a timer can consult this first and
// only probe during genuine inbound silence.
//
// False means "no evidence", not "unreachable": a visor nobody has contacted is
// indistinguishable from one nobody can contact, which is exactly the case where an
// active probe is worth its cost.
func (c *EntityCommon) InboundSince(t time.Time) bool {
	ns := c.lastInbound.Load()
	return ns != 0 && ns > t.UnixNano()
}

// Logger obtains the logger.
func (c *EntityCommon) Logger() logging.FieldLogger { return c.log }

// SetLogger sets the internal logger.
// This should be called before we serve.
func (c *EntityCommon) SetLogger(log logging.FieldLogger) { c.log = log }

// SetDHTBootstrap marks this entity as a DHT bootstrap node.
// When set, the server's discovery entry includes dht_bootstrap=true
// so visors know to use this server for DHT bootstrapping.
func (c *EntityCommon) SetDHTBootstrap(enabled bool) { c.dhtBootstrap = enabled }

// MasterLogger obtains the master logger.
func (c *EntityCommon) MasterLogger() *logging.MasterLogger { return c.mlog }

// SetMasterLogger sets the internal master logger.
// This should be called before we serve.
func (c *EntityCommon) SetMasterLogger(mlog *logging.MasterLogger) { c.mlog = mlog }

func (c *EntityCommon) session(pk cipher.PubKey) (*SessionCommon, bool) {
	c.sessionsMx.Lock()
	dSes, ok := c.sessions[pk]
	c.sessionsMx.Unlock()
	return dSes, ok
}

// serverSession obtains a session as a server.
func (c *EntityCommon) serverSession(pk cipher.PubKey) (ServerSession, bool) {
	ses, ok := c.session(pk)
	if !ok && c.relaySessionLookup != nil {
		ses, ok = c.relaySessionLookup(pk)
	}
	return ServerSession{SessionCommon: ses}, ok
}

// forwardSessions returns the sessions a request for dst may be forwarded
// over when dst is not attached locally: a server's peer servers, or a
// relaying client's own server sessions (ordered for dst). nil = no forwarding.
func (c *EntityCommon) forwardSessions(dst cipher.PubKey) []ServerSession {
	if c.peerSessionsFunc != nil {
		return c.peerServerSessions()
	}
	if c.forwardSessionsFunc == nil {
		return nil
	}
	raw := c.forwardSessionsFunc(dst)
	sessions := make([]ServerSession, len(raw))
	for i, ses := range raw {
		sessions[i] = ServerSession{SessionCommon: ses}
	}
	return sessions
}

// peerServerSessions returns all peer server sessions for mesh forwarding.
func (c *EntityCommon) peerServerSessions() []ServerSession {
	if c.peerSessionsFunc == nil {
		return nil
	}
	raw := c.peerSessionsFunc()
	sessions := make([]ServerSession, len(raw))
	for i, ses := range raw {
		sessions[i] = ServerSession{SessionCommon: ses}
	}
	return sessions
}

// peerAnnounceAllowed reports whether an inbound peer announcement from
// remotePK should be honored (feature opted in + PK allowlisted).
func (c *EntityCommon) peerAnnounceAllowed(remotePK cipher.PubKey) bool {
	if c.peerAnnounceAllowedFunc == nil {
		return false
	}
	return c.peerAnnounceAllowedFunc(remotePK)
}

// relayPeerShareDivisor bounds how much of the global relay budget any ONE
// attached peer may hold: maxRelayedStreams / this. The global cap alone is
// not a fair share — it is a single counter, so the first peer to open 4096
// streams starves every other peer on the hub, and the victims see refused
// streams that look like unreachable services rather than a busy relay.
//
// A hub is exactly where that matters. Visors attach to a visor co-resident
// with a dmsg server precisely because it is well connected, so the peers
// sharing one budget are many and mutually unaware. libp2p's circuit relay
// pairs its global reservation cap with a per-peer circuit cap for this
// reason; a global-only cap was one of the things that made v1 relays "an
// expensive proposition requiring dedicated hosts".
//
// Four is deliberately generous: it bounds the blast radius to a quarter
// rather than partitioning the budget evenly across an unknown peer count,
// which would starve a legitimate heavy user to protect against a
// hypothetical one. An operator who wants a tighter share lowers
// dmsg.relay_max_streams, which now takes effect (it was silently dropped by
// the config codec until #4811).
const relayPeerShareDivisor = 4

// maxRelayedStreamsPerPeer is the per-peer ceiling, never below one: a cap so
// small that the share rounds to zero would refuse every relayed stream and
// read as a broken relay rather than a strict one.
func (c *EntityCommon) maxRelayedStreamsPerPeer() int64 {
	share := int64(c.maxRelayedStreams) / relayPeerShareDivisor
	if share < 1 {
		return 1
	}
	return share
}

// tryAcquireRelaySlot reserves capacity for one peer-relayed stream on behalf
// of peer, reporting false when either the global budget or that peer's share
// of it is exhausted. A zero/unset cap means relaying is not configured
// (client entities) — reject rather than relay unbounded. Pair every true
// return with a releaseRelaySlot for the same peer.
func (c *EntityCommon) tryAcquireRelaySlot(peer cipher.PubKey) bool {
	if c.maxRelayedStreams <= 0 || c.relayPaused.Load() {
		return false
	}
	perPeer := c.maxRelayedStreamsPerPeer()

	c.relayShareMx.Lock()
	if c.relayShare == nil {
		c.relayShare = make(map[cipher.PubKey]int64)
	}
	if c.relayShare[peer] >= perPeer {
		c.relayShareMx.Unlock()
		return false
	}
	c.relayShare[peer]++
	c.relayShareMx.Unlock()

	if c.relayedStreams.Add(1) > int64(c.maxRelayedStreams) {
		c.relayedStreams.Add(-1)
		c.releasePeerShare(peer)
		return false
	}
	return true
}

// releaseRelaySlot returns a slot reserved by tryAcquireRelaySlot.
func (c *EntityCommon) releaseRelaySlot(peer cipher.PubKey) {
	c.relayedStreams.Add(-1)
	c.releasePeerShare(peer)
}

// releasePeerShare drops one of peer's held slots, deleting the entry at zero
// so the map tracks live relaying rather than every peer ever seen.
func (c *EntityCommon) releasePeerShare(peer cipher.PubKey) {
	c.relayShareMx.Lock()
	defer c.relayShareMx.Unlock()
	if n := c.relayShare[peer]; n > 1 {
		c.relayShare[peer] = n - 1
	} else {
		delete(c.relayShare, peer)
	}
}

// promoteToPeer files an announced inbound session in the server's peer
// set so the reverse path can forward client streams to it. No-op when
// the feature is not configured.
func (c *EntityCommon) promoteToPeer(remotePK cipher.PubKey, ses *SessionCommon) {
	if c.promoteToPeerFunc != nil {
		c.promoteToPeerFunc(remotePK, ses)
	}
}

// clientSession obtains a session as a client.
func (c *EntityCommon) clientSession(porter *netutil.Porter, pk cipher.PubKey) (ClientSession, bool) {
	ses, ok := c.session(pk)
	return ClientSession{SessionCommon: ses, porter: porter}, ok
}

func (c *EntityCommon) allClientSessions(porter *netutil.Porter) []ClientSession {
	c.sessionsMx.Lock()
	sessions := make([]ClientSession, 0, len(c.sessions))
	for _, ses := range c.sessions {
		sessions = append(sessions, ClientSession{SessionCommon: ses, porter: porter})
	}
	c.sessionsMx.Unlock()
	return sessions
}

// SessionCount returns the number of sessions.
func (c *EntityCommon) SessionCount() int {
	c.sessionsMx.Lock()
	n := len(c.sessions)
	c.sessionsMx.Unlock()
	return n
}

// setSession installs dSes as THE session for its remote PK and always
// succeeds. If a session for that PK already exists it is replaced and the
// predecessor is closed.
//
// Newest-session-wins is the correct policy because exactly one session per
// remote PK is ever valid: a well-behaved peer keeps a single session per
// remote and only re-dials after its previous link died. The common case is a
// half-dead link — the TCP died without a FIN/RST, so the old session's serve
// loop is still parked in AcceptStream and has NOT errored out, leaving the
// stale session in the map. The previous policy REJECTED the reconnecting
// session and kept the corpse, so:
//   - inbound stream bridging (server_session.go: serverSession →
//     forwardRequest) kept targeting the dead session and blocked for the
//     full HandshakeTimeout on every dial — observed as "delegated server
//     advertised but unreachable (5s)", which starved multihop route setup
//     (every hop dialed pk@136 hung 5s, exhausting the id-reservation budget
//     → "dmsg error 202 - cannot connect to delegated server"); and
//   - zombie accept-loop goroutines accumulated (21 serve goroutines observed
//     on a visor with only 8 reachable servers).
//
// The evicted predecessor's serve goroutine unwinds and calls delSession,
// which is identity-checked so it cannot remove the live replacement.
func (c *EntityCommon) setSession(ctx context.Context, dSes *SessionCommon) {
	c.sessionsMx.Lock()
	old, hadOld := c.sessions[dSes.RemotePK()]
	if hadOld && old == dSes {
		c.sessionsMx.Unlock()
		return
	}
	c.sessions[dSes.RemotePK()] = dSes
	cb := c.setSessionCallback
	c.sessionsMx.Unlock()

	if hadOld {
		// Close the stale predecessor OUTSIDE sessionsMx — Close does IO
		// and can take other locks; holding sessionsMx across it risks the
		// serveStream→session self-deadlock documented in updateServerEntry.
		_ = old.Close() //nolint:errcheck
	}

	if cb != nil {
		if err := cb(ctx); err != nil {
			c.log.
				WithField("func", "EntityCommon.setSession").
				WithError(err).
				Warn("Callback returned non-nil error.\n")
		}
	}
}

// delSession removes the session for pk, but only when the currently-stored
// session is dSes. The identity check is essential now that setSession
// replaces stale sessions on reconnect: when an evicted predecessor's serve
// goroutine unwinds it calls delSession, and an unconditional delete would
// remove the LIVE replacement that setSession just installed. A nil dSes
// deletes unconditionally for callers that hold no session reference.
func (c *EntityCommon) delSession(ctx context.Context, pk cipher.PubKey, dSes *SessionCommon) {
	c.sessionsMx.Lock()
	cur, ok := c.sessions[pk]
	if !ok || (dSes != nil && cur != dSes) {
		c.sessionsMx.Unlock()
		return
	}
	delete(c.sessions, pk)
	cb := c.delSessionCallback
	c.sessionsMx.Unlock()

	if cb != nil {
		if err := cb(ctx); err != nil {
			c.log.
				WithField("func", "EntityCommon.delSession").
				WithError(err).
				Warn("Callback returned non-nil error.\n")
		}
	}
}

// updateServerEntry updates the dmsg server's entry within all
// configured dmsg-discoveries. Each endpoint is updated independently
// — a per-discovery advertised address (when set) overrides the
// default addr argument for that endpoint only.
//
// If 'addr' is an empty string AND no endpoint provides its own
// advertised address, no update is performed for that endpoint
// (preserving the legacy "empty addr = skip update" semantics).
func (c *EntityCommon) updateServerEntry(ctx context.Context, addr, addrV6 string, maxSessions int, authPassphrase string) (err error) {
	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("updateServerEntry: no discoveries configured")
	}

	// Snapshot session count under sessionsMx and release before any IO.
	// Holding sessionsMx across ep.Client.Entry / PutEntry self-deadlocks
	// the server: when the disc client is dmsgfirst, the discovery roundtrip
	// dials over DMSG, and every concurrent stream forward through this
	// server (server_session.go: serveStream → entity.serverSession →
	// EntityCommon.session) wants the same mutex. Same shape as the
	// client-side fix in PR #2443.
	c.sessionsMx.Lock()
	availableSessions := maxSessions - len(c.sessions)
	c.sessionsMx.Unlock()
	if availableSessions < 0 {
		availableSessions = 0
	}

	// Aggregate errors across endpoints. We return the first non-nil
	// error so the caller's existing "log on error, retry on next
	// tick" behavior keeps working — a transient failure on one
	// discovery doesn't mask a successful update to another.
	var firstErr error
	anyOK := false
	for _, ep := range endpoints {
		epAddr := addr
		if ep.AdvertisedAddr != "" {
			epAddr = ep.AdvertisedAddr
		}
		// A bind address such as [::]:port is not dialable, so register no
		// server half rather than one discovery refuses and clients cannot use.
		if epAddr == "" || disc.AddressUnspecified(epAddr) {
			continue
		}
		// V6 follows the same per-endpoint-override semantics as v4:
		// a non-empty per-endpoint AdvertisedAddrV6 wins; otherwise
		// fall back to the entity-level addrV6 (empty when the
		// server isn't dual-stack-configured). Empty addrV6 → v4-only
		// entry, preserving backward compat for pre-#1525 servers.
		epAddrV6 := addrV6
		if ep.AdvertisedAddrV6 != "" {
			epAddrV6 = ep.AdvertisedAddrV6
		}
		if updateErr := c.updateServerEntryOnEndpoint(ctx, ep, epAddr, epAddrV6, availableSessions, authPassphrase); updateErr != nil {
			if firstErr == nil {
				firstErr = updateErr
			}
			c.log.WithError(updateErr).WithField("discovery_pk", ep.PK).Debug("server entry update failed for discovery; will retry next tick")
			continue
		}
		anyOK = true
	}
	if anyOK {
		c.recordUpdate()
	}
	return firstErr
}

// setAdvertisedUDPAddr records the QUIC (UDP) endpoint to advertise. Safe to
// call from the ServeQUIC goroutine while the entry-update loop reads it.
func (c *EntityCommon) setAdvertisedUDPAddr(addr string) {
	c.advertisedMx.Lock()
	c.advertisedUDPAddr = addr
	c.advertisedMx.Unlock()
}

// setAdvertisedWSAddr records the WebSocket endpoint URL to advertise. Safe to
// call from the ServeWS goroutine while the entry-update loop reads it.
func (c *EntityCommon) setAdvertisedWSAddr(url string) {
	c.advertisedMx.Lock()
	c.advertisedWSAddr = url
	c.advertisedMx.Unlock()
}

// setAdvertisedWT records the WebTransport endpoint URL, its cert hash and the
// hash of the certificate after its next rotation, to advertise. Safe to call
// from the ServeWebTransport goroutine while the entry-update loop reads them.
func (c *EntityCommon) setAdvertisedWT(url string, certHash, nextHash [32]byte) {
	c.advertisedMx.Lock()
	c.advertisedWTAddr = url
	c.advertisedWTCertHash = certHash
	c.advertisedWTNextHash = nextHash
	c.advertisedMx.Unlock()
}

// advertisedEndpoints returns a consistent snapshot of the advertised optional
// endpoints for the entry-update loop.
func (c *EntityCommon) advertisedEndpoints() (udp, ws, wt string, wtCertHash, wtNextHash [32]byte) {
	c.advertisedMx.RLock()
	defer c.advertisedMx.RUnlock()
	return c.advertisedUDPAddr, c.advertisedWSAddr, c.advertisedWTAddr, c.advertisedWTCertHash, c.advertisedWTNextHash
}

// updateServerEntryOnEndpoint runs the read-modify-write registration
// cycle against a single discovery endpoint. addrV6 is the optional
// IPv6 counterpart to addr — empty when the server is v4-only, which
// keeps the entry's AddressV6 field omitempty-elided exactly as
// pre-#1525.
func (c *EntityCommon) updateServerEntryOnEndpoint(ctx context.Context, ep *discoveryEndpoint, addr, addrV6 string, availableSessions int, authPassphrase string) error {
	entry, err := ep.Client.Entry(ctx, c.pk)
	if err != nil {
		entry = disc.NewServerEntry(c.pk, 0, addr, availableSessions)
		entry.Server.AddressV6 = addrV6
		entry.Server.DHTBootstrap = c.dhtBootstrap
		if c.serverVersion != "" {
			entry.Version = c.serverVersion
		}
		if err := entry.Sign(c.sk); err != nil {
			return err
		}
		return ep.Client.PostEntry(ctx, entry)
	}

	// The key is already registered as a client: a visor running the
	// in-process dmsg server on its own key. One Entry carries a Client and a
	// Server section independently (Validate requires only that at least one
	// is present), so ADD the server half to the existing entry rather than
	// refusing it. Refusing is what made the two roles unable to share a key
	// at all: whichever registered first locked the other out permanently,
	// and silently, since this error is only ever logged by a retry loop.
	serverAdded := entry.Server == nil
	if serverAdded {
		entry.Server = &disc.Server{Address: addr, AvailableSessions: availableSessions}
	}

	if authPassphrase != "" {
		entry.Server.ServerType = authPassphrase
	}

	advUDPAddr, advWSAddr, advWTAddr, advWTCertHash, advWTNextHash := c.advertisedEndpoints()

	sessionsDelta := entry.Server.AvailableSessions != availableSessions
	addrDelta := entry.Server.Address != addr
	addrV6Delta := entry.Server.AddressV6 != addrV6
	udpDelta := entry.Server.AddressUDP != advUDPAddr
	wsDelta := entry.Server.AddressWS != advWSAddr
	wtCertHashHex, wtNextHashHex := "", ""
	if advWTAddr != "" {
		wtCertHashHex = hex.EncodeToString(advWTCertHash[:])
		if advWTNextHash != ([32]byte{}) {
			wtNextHashHex = hex.EncodeToString(advWTNextHash[:])
		}
	}
	wtDelta := entry.Server.AddressWT != advWTAddr || entry.Server.CertHashWT != wtCertHashHex ||
		entry.Server.CertHashWTNext != wtNextHashHex
	versionDelta := c.serverVersion != "" && entry.Version != c.serverVersion

	// No update needed if entry has no delta AND update is not due.
	if _, due := c.updateIsDue(); !serverAdded && !sessionsDelta && !addrDelta && !addrV6Delta && !udpDelta && !wsDelta && !wtDelta && !versionDelta && !due {
		return nil
	}

	log := c.log
	if sessionsDelta {
		entry.Server.AvailableSessions = availableSessions
		log = log.WithField("available_sessions", entry.Server.AvailableSessions)
	}
	if addrDelta {
		entry.Server.Address = addr
		log = log.WithField("addr", entry.Server.Address)
	}
	if addrV6Delta {
		entry.Server.AddressV6 = addrV6
		log = log.WithField("addr_v6", entry.Server.AddressV6)
	}
	// Advertise the QUIC (UDP) endpoint + Protocol "quic" when the server runs
	// a QUIC listener (#2607 dmsg-over-QUIC). QUIC-capable clients dial it;
	// others keep using Address (TCP).
	if advUDPAddr != "" {
		entry.Server.AddressUDP = advUDPAddr
		entry.Protocol = "quic"
		log = log.WithField("addr_udp", entry.Server.AddressUDP)
	}
	// Advertise the WebSocket endpoint when the server runs a WS listener
	// (dmsg-over-WebSocket). Unlike QUIC this does NOT touch Protocol: WS runs
	// the same Noise+yamux stack, so the entry can carry Address (TCP),
	// AddressUDP (QUIC) and AddressWS simultaneously, each dialed by the
	// clients that can use it.
	if advWSAddr != "" {
		entry.Server.AddressWS = advWSAddr
		log = log.WithField("addr_ws", entry.Server.AddressWS)
	}
	// Advertise the WebTransport endpoint + its cert hash when the server runs a
	// WT listener (dmsg-over-WebTransport). Like WS this does NOT touch Protocol —
	// it carries the same Noise+yamux stack. The cert hash lets a browser pin a
	// CA-free self-signed cert via serverCertificateHashes.
	if advWTAddr != "" {
		entry.Server.AddressWT = advWTAddr
		entry.Server.CertHashWT = wtCertHashHex
		entry.Server.CertHashWTNext = wtNextHashHex
		log = log.WithField("addr_wt", entry.Server.AddressWT)
	}
	if versionDelta {
		entry.Version = c.serverVersion
		log = log.WithField("entry_version", entry.Version)
	}
	// Propagate DHT bootstrap status to discovery entry.
	entry.Server.DHTBootstrap = c.dhtBootstrap
	log.Debug("Updating entry.")

	return ep.Client.PutEntry(ctx, c.sk, entry)
}

func (c *EntityCommon) updateServerEntryLoop(ctx context.Context, addr, addrV6 string, maxSessions int, authPassphrase string) {
	t := time.NewTimer(c.updateInterval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-t.C:
			if lastUpdate, due := c.updateIsDue(); !due {
				t.Reset(c.updateInterval - time.Since(lastUpdate))
				continue
			}

			err := c.updateServerEntry(ctx, addr, addrV6, maxSessions, authPassphrase)
			if err != nil {
				c.log.WithError(err).Warn("Failed to update discovery entry.")
			}

			t.Reset(c.updateInterval)

		case <-c.entryNudge:
			// Client connected/disconnected — debounce to batch rapid changes.
			select {
			case <-time.After(entryUpdateDebounce):
			case <-ctx.Done():
				return
			}
			// Drain additional nudges.
			for {
				select {
				case <-c.entryNudge:
				default:
					goto serverUpdate
				}
			}
		serverUpdate:
			// Coalesce rapid session-churn nudges. AvailableSessions is a soft
			// capacity hint that doesn't need per-session freshness, and
			// re-registering on every change is a POST (a full Noise handshake)
			// per change on the discovery — under churn that snowballs into a
			// handshake storm. If we registered within entryUpdateMinInterval,
			// skip: the periodic timer (or a later nudge past the interval)
			// publishes the change within at most updateInterval.
			if c.updatedWithin(entryUpdateMinInterval) {
				continue
			}
			err := c.updateServerEntry(ctx, addr, addrV6, maxSessions, authPassphrase)
			if err != nil {
				c.log.WithError(err).Warn("Failed to update discovery entry (nudge).")
			}
			t.Reset(c.updateInterval)
		}
	}
}

// isEntryNotFound reports whether err is the discovery's "entry not found"
// result — i.e. the client genuinely has no entry yet, so a fresh sequence-0
// registration is correct. It checks BOTH the typed sentinel and the message
// string: the raw httpClient returns the disc.ErrKeyNotFound sentinel, but the
// dmsgfirst/fallback clients and the test mock stringify it across the
// dmsg-HTTP boundary (the same reason dmsgfirst string-matches the 202 error),
// so errors.Is alone is not reliable here. Any OTHER error is transient (the
// entry probably exists at a sequence we just couldn't read) and must NOT
// trigger a sequence-0 re-registration, which the discovery rejects 422.
func isEntryNotFound(err error) bool {
	return err != nil &&
		(errors.Is(err, disc.ErrKeyNotFound) ||
			strings.Contains(err.Error(), disc.ErrKeyNotFound.Error()))
}

func (c *EntityCommon) initilizeClientEntry(ctx context.Context, clientType string, protocol string) (err error) {
	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("initilizeClientEntry: no discoveries configured")
	}

	c.sessionsMx.Lock()
	srvPKs := make([]cipher.PubKey, 0, len(c.sessions))
	for pk := range c.sessions {
		// A relay reached over skynet is not a discovery-registered server:
		// nobody can resolve it, so advertising it as delegated only misleads.
		if c.sessions[pk].carrier == CarrierSkynet {
			continue
		}
		srvPKs = append(srvPKs, pk)
	}
	c.sessionsMx.Unlock()

	// Deliberately no recordUpdate() anywhere below. lastUpdate means "the
	// delegated-server set now in discovery is current", and this function
	// asserts nothing of the sort: it runs before any session exists, so the
	// entry it posts carries an EMPTY srvPKs, and on the already-registered
	// path it writes nothing at all. Stamping lastUpdate here pushed the first
	// real publish a whole updateInterval — 30 m once the CXO keepalive is
	// healthy — into the future, so a client that failed its first publish
	// stayed advertised with no delegated servers for that long.
	var firstErr error
	for _, ep := range endpoints {
		_, lookupErr := ep.Client.Entry(ctx, c.pk)
		if lookupErr == nil {
			continue
		}
		// Only a genuine "entry not found" means we should register a fresh
		// entry at sequence 0. Any other lookup error is transient (EOF /
		// timeout / dmsg session not ready during the startup burst — the
		// same race that produces the "Failed to dial server for IP" EOF):
		// the entry almost certainly EXISTS at some sequence N we just
		// couldn't read, so POSTing a sequence-0 entry would be rejected
		// "sequence field of new entry is not sequence of old entry + 1"
		// (422). Surface the transient error so the caller retries the
		// initial post once the fetch works, instead of clobbering.
		if !isEntryNotFound(lookupErr) {
			if firstErr == nil {
				firstErr = lookupErr
			}
			continue
		}
		entry := disc.NewClientEntry(c.pk, 0, srvPKs)
		entry.ClientType = clientType
		entry.Protocol = protocol
		entry.PQBinding = c.pqBinding.Load()
		if signErr := entry.Sign(c.sk); signErr != nil {
			if firstErr == nil {
				firstErr = signErr
			}
			continue
		}
		if postErr := ep.Client.PostEntry(ctx, entry); postErr != nil {
			c.pqBindingRefusedCheck(postErr)
			if firstErr == nil {
				firstErr = postErr
			}
			continue
		}
		c.pqBindingSentMark(entry)
	}
	return firstErr
}

// EntryPublishFunc receives a copy of the client's discovery entry each time it
// is successfully (re)registered with the primary discovery. See
// EntityCommon.SetEntryPublishHook and entryPublishHook.
type EntryPublishFunc = func(*disc.Entry)

// SetEntryPublishHook installs (or, with nil, clears) a callback invoked with
// the client's canonical discovery entry after each successful registration
// with the primary discovery. Used by the visor to mirror the entry onto a CXO
// feed. Safe to call concurrently with the entry-update loop.
//
// The hook runs synchronously on the entry-update goroutine, so it MUST NOT
// block — a well-behaved installer only hands the entry to a batched/async
// sink (e.g. treestore.Publisher.Put, which coalesces into the next
// BatchWindow tick) and returns immediately.
func (c *EntityCommon) SetEntryPublishHook(fn EntryPublishFunc) {
	if fn == nil {
		c.entryPublishHook.Store(nil)
		return
	}
	c.entryPublishHook.Store(&fn)
}

// SetPQBinding sets the pq binding published in this client's discovery entry
// (docs/design/pq-identity.md §5) and asks for an entry update to carry it.
func (c *EntityCommon) SetPQBinding(b *pqbinding.Binding) {
	c.pqBinding.Store(b)
	c.pqBindingSent.Store(false)
	c.nudgeEntryUpdate()
}

// SetPQBindingRefusedHook installs (or, with nil, clears) a callback run when
// discovery refuses the published binding. It runs on the entry-update
// goroutine and must not block.
func (c *EntityCommon) SetPQBindingRefusedHook(fn func(error)) {
	if fn == nil {
		c.pqBindingRefusedHook.Store(nil)
		return
	}
	c.pqBindingRefusedHook.Store(&fn)
}

// PQBinding returns the pq binding this client publishes, or nil.
func (c *EntityCommon) PQBinding() *pqbinding.Binding {
	return c.pqBinding.Load()
}

// pqBindingPending reports whether a binding is set that no publish carried yet.
func (c *EntityCommon) pqBindingPending() bool {
	return c.pqBinding.Load() != nil && !c.pqBindingSent.Load()
}

// pqBindingSentMark records that a published entry carried the binding.
func (c *EntityCommon) pqBindingSentMark(entry *disc.Entry) {
	if entry.PQBinding != nil {
		c.pqBindingSent.Store(true)
	}
}

// pqBindingRefusedCheck stops publishing the binding when discovery refused
// it, so the entry itself keeps registering.
func (c *EntityCommon) pqBindingRefusedCheck(err error) {
	if !errors.Is(err, disc.ErrPQBindingConflict) && !errors.Is(err, disc.ErrValidationPQBinding) {
		return
	}
	if c.pqBinding.Swap(nil) != nil {
		c.log.WithError(err).Error("Discovery refused this visor's pq binding; the entry is published without it until the binding is rebound")
		if fn := c.pqBindingRefusedHook.Load(); fn != nil {
			(*fn)(err)
		}
	}
}

// fireEntryPublishHook invokes the installed publish hook, if any, with entry.
func (c *EntityCommon) fireEntryPublishHook(entry *disc.Entry) {
	if entry == nil {
		return
	}
	if fn := c.entryPublishHook.Load(); fn != nil {
		(*fn)(entry)
	}
}

func (c *EntityCommon) updateClientEntry(ctx context.Context, done chan struct{}, clientType string) (err error) {
	if isClosed(done) {
		return nil
	}
	// Gated here rather than only in updateClientEntryLoop so EVERY publish path
	// is covered — the first-session callback publishes directly to get an entry
	// in place before Ready fires, and the nudge path calls in too.
	if c.noRegister {
		return nil
	}

	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("updateClientEntry: no discoveries configured")
	}

	// Snapshot the connected-server PK set under sessionsMx and release
	// before any IO. Holding sessionsMx across ep.Client.Entry() / PutEntry()
	// self-deadlocks now that the disc client (dmsgfirst) dials over DMSG —
	// HTTPTransport.RoundTrip → DialStream → sortedDelegatedSessions →
	// session() also wants sessionsMx, on this same goroutine.
	c.sessionsMx.Lock()
	srvPKs := make([]cipher.PubKey, 0, len(c.sessions))
	for pk := range c.sessions {
		// A relay reached over skynet is not a discovery-registered server:
		// nobody can resolve it, so advertising it as delegated only misleads.
		if c.sessions[pk].carrier == CarrierSkynet {
			continue
		}
		srvPKs = append(srvPKs, pk)
	}
	c.sessionsMx.Unlock()

	// Short-circuit: if the delegated server set we're about to publish
	// is identical to what we last successfully pushed AND an update
	// isn't due on the timer, skip both the GET and the PUT. Without
	// this guard every session add/remove generates an HTTP GET to
	// dmsg-discovery regardless of whether anything actually changed,
	// which under reconnect storms sends the discovery service into
	// 100%+ CPU and saturates its ingress bandwidth.
	c.pushedSrvPKsMx.Lock()
	lastPushed := c.lastPushedSrvPKs
	c.pushedSrvPKsMx.Unlock()
	if c.relayOnly && len(srvPKs) == 0 {
		// Relay-only and riding the relay: no server session, nothing to name in
		// an entry. Take down the one published while servers were held; peers
		// reach this client over skynet, not through a server it left.
		if len(lastPushed) > 0 {
			c.deleteOwnEntry(ctx)
			c.pushedSrvPKsMx.Lock()
			c.lastPushedSrvPKs = []cipher.PubKey{}
			c.pushedSrvPKsMx.Unlock()
		}
		return nil
	}
	pqPending := c.pqBindingPending()
	if _, due := c.updateIsDue(); !due && !pqPending && lastPushed != nil && cipher.SamePubKeys(srvPKs, lastPushed) {
		return nil
	}

	// This client has never published a delegated-server set of its own, and it
	// now has one to publish: force the write through even if the read-modify-
	// write below finds a matching set already on record. See the mustPublish
	// argument of updateClientEntryOnEndpoint for why "already matching" is not
	// the same as "already published". A pq binding no publish carried yet
	// forces one write too.
	mustPublish := (lastPushed == nil && len(srvPKs) > 0) || pqPending

	var firstErr error
	anyOK := false
	// Re-check shutdown immediately before the publish IO. The work above
	// (session snapshot + endpoint resolution) can take time, and Close() may
	// have fired since the top-of-function check. Without this a PutEntry can
	// land AFTER Close()'s delEntry, leaving a zombie "advertised but
	// unreachable" client entry until its TTL — the same pathology fixed on the
	// server side (#3145). Narrows the window sharply; a full join is deferred
	// because the client wg machinery intentionally avoids wg.Add on these
	// background loops to dodge an Add-after-Wait race (see Client.closed and
	// the comment at client.go:145-148).
	if isClosed(done) {
		return nil
	}

	// Serialize this entity's read-modify-write against the discovery: the GET
	// in updateClientEntryOnEndpoint and its PUT must not interleave with another
	// publisher's, or one of them posts a stale sequence and is rejected 422
	// (#4086). Acquisition honors ctx and done, so a stuck holder cannot wedge
	// its callers the way the plain mutex did in #3157/#3168; a caller that times
	// out simply retries on the next tick. Nil-checked because a zero-value
	// EntityCommon (tests) never ran init.
	if sem := c.entryUpdateSem; sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return nil
		}
	}

	var publishedEntry *disc.Entry
	for i, ep := range endpoints {
		entry, updateErr := c.updateClientEntryOnEndpoint(ctx, ep, clientType, srvPKs, mustPublish)
		if updateErr != nil {
			if firstErr == nil {
				firstErr = updateErr
			}
			c.log.WithError(updateErr).Debug("client entry update failed for discovery; will retry next tick")
			continue
		}
		anyOK = true
		// Mirror only the PRIMARY discovery's entry onto the CXO feed:
		// sequences are per-discovery, and the primary (endpoints[0], ==
		// c.dc) is the canonical one. entry is nil when nothing was written
		// (short-circuit), in which case we don't disturb the CXO feed —
		// the publisher's heartbeat keeps it warm without a re-publish.
		if i == 0 {
			publishedEntry = entry
		}
	}
	if publishedEntry != nil {
		c.fireEntryPublishHook(publishedEntry)
	}
	if anyOK {
		c.recordUpdate()
		c.pushedSrvPKsMx.Lock()
		// Defensive copy — caller may retain srvPKs in log output, so
		// copying is cheap and keeps ownership clean.
		pushed := make([]cipher.PubKey, len(srvPKs))
		copy(pushed, srvPKs)
		c.lastPushedSrvPKs = pushed
		c.pushedSrvPKsMx.Unlock()
	}
	return firstErr
}

// updateClientEntryOnEndpoint runs the read-modify-write registration
// cycle against a single discovery endpoint.
//
// mustPublish forces the PUT even when the entry read back already carries the
// delegated servers we would write. The read is not proof of publication: a
// visor's disc client is a registering fallback whose READS resolve
// direct-first (pkg/dmsg/dmsgclient/fallback_disc.go), and the visor seeds its
// OWN pk into that direct client (pkg/visor/init_dmsg.go), where
// direct.GetAllEntries synthesizes a self-entry listing every CONFIGURED server
// as delegated. So the entry compared against here can be a local fiction that
// the real dmsg-discovery has never seen. When the configured server set
// happens to equal the live session set — a single-server deployment, i.e.
// every e2e run — sameSrvPKs was true on the very first publish and the client
// silently skipped it, staying absent from discovery until the periodic tick
// (UpdateInterval, 5 min for clients) came round. Callers pass mustPublish for
// the first publish only, so the steady-state suppression that keeps reconnect
// storms off the discovery is unaffected.
// updateClientEntryOnEndpoint (re)registers this client's entry with a single
// discovery endpoint. On a successful POST/PUT it returns the canonical entry
// that dmsg-discovery accepted (Sequence/Signature authoritative — PutEntry
// mutates them in place); it returns (nil, nil) when no update was needed and
// (nil, err) on failure. The caller uses the returned entry to mirror the
// registration onto a CXO feed for the primary discovery only.
func (c *EntityCommon) updateClientEntryOnEndpoint(ctx context.Context, ep *discoveryEndpoint, clientType string, srvPKs []cipher.PubKey, mustPublish bool) (*disc.Entry, error) {
	entry, err := ep.Client.Entry(ctx, c.pk)
	if err != nil {
		// Only register a fresh sequence-0 entry when the entry is
		// genuinely absent. A transient lookup failure (EOF/timeout) does
		// NOT mean the entry is gone — POSTing sequence 0 over an existing
		// entry is rejected 422 "not old + 1". Return the error and let the
		// update loop retry on the next tick.
		if !isEntryNotFound(err) {
			return nil, err
		}
		entry = disc.NewClientEntry(c.pk, 0, srvPKs)
		entry.ClientType = clientType
		entry.PQBinding = c.pqBinding.Load()
		if err := entry.Sign(c.sk); err != nil {
			return nil, err
		}
		if err := ep.Client.PostEntry(ctx, entry); err != nil {
			c.pqBindingRefusedCheck(err)
			return nil, err
		}
		c.pqBindingSentMark(entry)
		return entry, nil
	}

	// The key is already registered as a server: the same key also running a
	// dmsg server. ADD the client half to that entry. Replacing it with a
	// fresh sequence-0 entry, as this used to, both dropped the server half
	// and was rejected outright, because a new entry's sequence must exceed
	// the stored one — so the client could never register at all.
	clientAdded := entry.Client == nil
	if clientAdded {
		entry.Client = &disc.Client{DelegatedServers: srvPKs}
	}

	// Whether the client's CURRENT delegated servers is the same as what would be advertised.
	sameSrvPKs := cipher.SamePubKeys(srvPKs, entry.Client.DelegatedServers)

	// No update is needed if delegated servers has no delta, an entry update is
	// not due, and this is not the client's first publish.
	if _, due := c.updateIsDue(); !clientAdded && sameSrvPKs && !due && !mustPublish {
		return nil, nil
	}

	entry.ClientType = clientType
	entry.Client.DelegatedServers = srvPKs
	entry.PQBinding = c.pqBinding.Load()
	c.log.WithField("entry", entry).Debug("Updating entry.")
	if err := ep.Client.PutEntry(ctx, c.sk, entry); err != nil {
		c.pqBindingRefusedCheck(err)
		return nil, err
	}
	c.pqBindingSentMark(entry)
	return entry, nil
}

// entryUpdateDebounce is how long to wait after a nudge before updating
// the discovery entry. This batches rapid session changes (e.g.,
// connecting to 6 servers at startup) into a single update.
//
// Reduced from 5 s to 1 s because the old value created a 5-second
// window in which the discovery entry still listed a dead server as a
// delegated server. Remote dials to this visor during that window
// would pick the dead server, fail with "cannot connect to delegated
// server" (dmsg error 202), and blow through the RSN's circuit
// breaker budget — see the production pathology where popular public
// visors accumulated open circuits because of this race. 1 s is still
// enough to coalesce the startup burst (typically 6 sessions
// establishing within <200 ms of each other) into a single update
// while shrinking the stale-entry window by 80 %.
const entryUpdateDebounce = 1 * time.Second

// entryUpdateMinInterval is the minimum spacing between nudge-driven SERVER
// entry re-registrations. A busy dmsg-server's AvailableSessions (= maxSessions
// − live sessions) changes on every client connect/disconnect, and each change
// nudges a re-registration — a POST to the discovery over a fresh dmsg stream
// with a full Noise (secp256k1 + PQ) handshake. Under heavy session churn that
// snowballs into a handshake storm that GC-thrashes the discovery. AvailableSessions
// is only a soft capacity hint for weighted server selection, so coalescing
// churn-driven updates to at most one per this interval (the periodic
// updateInterval still refreshes it, and a change still publishes within
// updateInterval) cuts the load by an order of magnitude with no meaningful loss
// of freshness. The client entry loop needs no equivalent: it already skips
// updates when its delegated-server set is unchanged (SamePubKeys guard).
const entryUpdateMinInterval = 10 * time.Second

// entryUpdateAttemptTimeout bounds a single updateClientEntry call so a
// stuck PUT (e.g. dmsg-HTTP stream-dial that the underlying transport never
// errors out of) doesn't hang the loop forever. Without this, a service
// whose first PUT-via-dmsg-HTTP raced its dmsg-disc peer's outbound-session
// establishment could stall here permanently — observed on a fresh dmsg-
// only deployment service post-autopull: nothing returns, nothing retries,
// the entry never registers.
const entryUpdateAttemptTimeout = 30 * time.Second

// entryUpdateMinBackoff / entryUpdateMaxBackoff bracket the exponential
// backoff applied when updateClientEntry returns a non-nil error. The loop
// otherwise rearms its timer at c.updateInterval (default 1 min, often 5
// in service configs) which would leave dmsg-only services unregistered
// for minutes after a transient publish failure.
const (
	entryUpdateMinBackoff = time.Second
	entryUpdateMaxBackoff = 30 * time.Second
)

// entryUpdateMaxFastRetries bounds how many consecutive failures keep the loop
// on the backoff ladder instead of the periodic cadence. 1+2+4+8+16+30+30+30 ≈
// 2 minutes of fast retries, which covers the transient failures the ladder is
// for (the dmsg-HTTP cold-start race, a discovery restart) without leaving a
// whole fleet retrying a genuinely-down discovery every 30 s.
const entryUpdateMaxFastRetries = 8

// entryFailureBackoff returns the delay before the next attempt after
// `consecutiveFailures` consecutive failed updates. Exponential, clamped
// to entryUpdateMaxBackoff.
func entryFailureBackoff(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 0 {
		return entryUpdateMinBackoff
	}
	d := entryUpdateMinBackoff << (consecutiveFailures - 1) //nolint:gosec
	if d <= 0 || d > entryUpdateMaxBackoff {
		return entryUpdateMaxBackoff
	}
	return d
}

func (c *EntityCommon) updateClientEntryLoop(ctx context.Context, done chan struct{}, clientType string) {
	// A client configured not to register never runs this loop.
	//
	// Before this existed, "do not register" could only be expressed by handing
	// the client a discovery whose writes are silent no-op successes —
	// direct.NewClient's PutEntry returns nil without publishing anything. The
	// loop then ran forever, reported success, and the client believed it had
	// advertised itself while being unresolvable by lookup. Making it explicit
	// means the caller says what it wants and the log says what happened.
	if c.noRegister {
		c.log.Debug("Discovery registration disabled; not publishing a client entry.")
		return
	}
	t := time.NewTimer(c.updateInterval)
	defer t.Stop()

	// runUpdate calls updateClientEntry with a per-attempt context timeout
	// and returns whether the attempt succeeded. The timeout bounds a stuck
	// underlying HTTP/dmsg-HTTP call without affecting the outer ctx the
	// service runs under.
	runUpdate := func(label string) bool {
		callCtx, cancel := context.WithTimeout(ctx, entryUpdateAttemptTimeout)
		defer cancel()
		if err := c.updateClientEntry(callCtx, done, clientType); err != nil {
			c.log.WithError(err).Warnf("Failed to update discovery entry (%s).", label)
			return false
		}
		return true
	}

	// rearm rearms the timer at either c.updateInterval on success or a
	// short exponential backoff on failure, so a transient publish failure
	// (e.g. dmsg-HTTP cold-start race) doesn't leave the service silently
	// unregistered for minutes.
	consecutiveFailures := 0
	rearm := func(ok bool) {
		if ok {
			consecutiveFailures = 0
			t.Reset(c.updateInterval)
			return
		}
		consecutiveFailures++
		t.Reset(entryFailureBackoff(consecutiveFailures))
	}
	// The first-session publish runs before this loop starts. If nothing has
	// been published, it failed or timed out, so start on the backoff ladder.
	if c.lastUpdate.Load() == 0 {
		rearm(false)
	}

	for {
		select {
		case <-ctx.Done():
			return

		case <-t.C:
			// The due-gate governs the PERIODIC tick only. A failed attempt
			// leaves lastUpdate untouched, so updateIsDue() is still false
			// when the short backoff timer that rearm() armed fires: gating
			// on it here resets the timer to the full updateInterval and
			// silently discards the retry. That is what has happened to every
			// retry since #3829 put this check in front of #3168's backoff —
			// a client whose publish lost the dmsg-HTTP cold-start race sat
			// in discovery with an EMPTY delegated-server set, unreachable by
			// lookup, until the whole interval elapsed,
			// and this branch logs nothing to say so.
			//
			// The bypass is capped rather than open-ended: past
			// entryUpdateMaxFastRetries the failure is not the transient race
			// the ladder is for, and letting every client in the fleet keep
			// hammering a discovery that is down at the 30 s backoff floor is
			// the handshake storm the coalescing elsewhere in this file exists
			// to avoid. Beyond the cap we fall back to the periodic cadence,
			// which still republishes — just once per updateInterval.
			if consecutiveFailures == 0 || consecutiveFailures > entryUpdateMaxFastRetries {
				if _, due := c.updateIsDue(); !due {
					// Re-evaluate every base updateInterval: while CXO keeps
					// the entry alive nothing is ever due, and the moment the
					// feed turns unhealthy or changes epoch the next tick
					// re-registers over HTTP.
					t.Reset(c.updateInterval)
					continue
				}
			}

			// updateClientEntry takes sessionsMx itself for its snapshot;
			// holding it here would self-deadlock via the dmsgfirst path.
			rearm(runUpdate("tick"))

		case <-c.entryNudge:
			// Session added/removed — debounce to batch rapid changes.
			select {
			case <-time.After(entryUpdateDebounce):
			case <-ctx.Done():
				return
			}
			// Drain any additional nudges that arrived during debounce.
			for {
				select {
				case <-c.entryNudge:
				default:
					goto clientUpdate
				}
			}
		clientUpdate:
			// See timer-tick comment above re: sessionsMx.
			rearm(runUpdate("nudge"))
		}
	}
}

func (c *EntityCommon) delEntry(ctx context.Context) (err error) {
	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("delEntry: no discoveries configured")
	}

	defer func() {
		if err == nil {
			c.log.Debug("Entry Deleted successfully.")
		}
	}()

	var firstErr error
	for _, ep := range endpoints {
		entry, lookupErr := ep.Client.Entry(ctx, c.pk)
		if lookupErr != nil {
			if firstErr == nil {
				firstErr = lookupErr
			}
			continue
		}
		c.log.WithField("entry", entry).Debug("Deleting entry.")
		if delErr := ep.Client.DelEntry(ctx, entry); delErr != nil && firstErr == nil {
			firstErr = delErr
		}
	}
	return firstErr
}

func getServerEntry(ctx context.Context, dc disc.APIClient, srvPK cipher.PubKey) (*disc.Entry, error) {
	entry, err := dc.Entry(ctx, srvPK)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiscEntryNotFound, err)
	}
	if entry.Server == nil {
		return nil, ErrDiscEntryIsNotServer
	}
	return entry, nil
}

func getClientEntry(ctx context.Context, dc disc.APIClient, clientPK cipher.PubKey) (*disc.Entry, error) {
	entry, err := dc.Entry(ctx, clientPK)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiscEntryNotFound, err)
	}
	if entry.Client == nil {
		return nil, ErrDiscEntryIsNotClient
	}
	if len(entry.Client.DelegatedServers) == 0 {
		return nil, ErrDiscEntryHasNoDelegated
	}
	return entry, nil
}

/*
	<<< Update interval helpers >>>
*/

func (c *EntityCommon) updateIsDue() (lastUpdate time.Time, due bool) {
	lastUpdate = time.Unix(0, c.lastUpdate.Load())
	if c.cxoKeepsEntryAlive() {
		return lastUpdate, false
	}
	return lastUpdate, time.Since(lastUpdate) >= c.updateInterval
}

// CXOKeepaliveFunc reports whether a registration-over-CXO feed is keeping
// this client's entry alive, and the epoch of the subscription doing it. The
// epoch changes whenever the subscription arrives on a new conn.
type CXOKeepaliveFunc func() (healthy bool, epoch uint64)

// cxoKeepsEntryAlive reports whether the periodic no-change re-registration
// can be skipped: the feed is healthy and on the epoch of the last update.
func (c *EntityCommon) cxoKeepsEntryAlive() bool {
	fn := c.cxoKeepaliveHealthyFn.Load()
	if fn == nil || c.lastUpdate.Load() == 0 {
		return false
	}
	healthy, epoch := (*fn)()
	return healthy && epoch == c.lastUpdateEpoch.Load()
}

// SetCXOKeepaliveHealthyFunc installs (or, with nil, clears) the predicate
// that reports whether this client's registration-over-CXO keepalive is
// healthy. See cxoKeepaliveHealthyFn. Safe to call concurrently with the
// entry-update loop.
func (c *EntityCommon) SetCXOKeepaliveHealthyFunc(fn CXOKeepaliveFunc) {
	if fn == nil {
		c.cxoKeepaliveHealthyFn.Store(nil)
		return
	}
	c.cxoKeepaliveHealthyFn.Store(&fn)
}

// updatedWithin reports whether the last discovery-entry update happened within
// the given duration — used to coalesce rapid nudge-driven re-registrations.
func (c *EntityCommon) updatedWithin(d time.Duration) bool {
	return time.Since(time.Unix(0, c.lastUpdate.Load())) < d
}

// nudgeEntryUpdate signals the update loop that a session changed and
// the discovery entry should be refreshed. Non-blocking — if a nudge
// is already pending, the loop will pick it up.
func (c *EntityCommon) nudgeEntryUpdate() {
	select {
	case c.entryNudge <- struct{}{}:
	default:
	}
}

func (c *EntityCommon) recordUpdate() {
	if fn := c.cxoKeepaliveHealthyFn.Load(); fn != nil {
		_, epoch := (*fn)()
		c.lastUpdateEpoch.Store(epoch)
	}
	c.lastUpdate.Store(time.Now().UnixNano())
}

// Unpublished reports whether this entity publishes no discovery entry
// (Config.NoRegister). For `visor state`.
func (c *EntityCommon) Unpublished() bool {
	return c.noRegister || (c.relayOnly && c.hasSkynetSession())
}

// RelayOnly reports Config.RelayOnly.
func (c *EntityCommon) RelayOnly() bool { return c.relayOnly }

// hasSkynetSession reports whether a session rides the skynet carrier (a relay).
func (c *EntityCommon) hasSkynetSession() bool {
	c.sessionsMx.Lock()
	defer c.sessionsMx.Unlock()
	for _, ses := range c.sessions {
		if ses.carrier == CarrierSkynet {
			return true
		}
	}
	return false
}

// deleteOwnEntry removes this entity's discovery entry if one exists — an
// unpublished client that was published in an earlier life (or by an older
// build) would otherwise keep advertising delegated servers it no longer
// holds sessions with. Best effort: a discovery that has no entry, or that
// cannot be reached, is left alone.
func (c *EntityCommon) deleteOwnEntry(ctx context.Context) {
	for _, ep := range c.snapshotDiscoveries() {
		callCtx, cancel := context.WithTimeout(ctx, entryUpdateAttemptTimeout)
		entry, err := ep.Client.Entry(callCtx, c.pk)
		if err != nil || entry == nil {
			cancel()
			continue
		}
		entry.Sequence++
		entry.Timestamp = time.Now().UnixNano()
		if err := entry.Sign(c.sk); err != nil {
			cancel()
			c.log.WithError(err).Debug("Unpublished client: could not sign stale entry for deletion.")
			continue
		}
		if err := ep.Client.DelEntry(callCtx, entry); err != nil {
			c.log.WithError(err).Debug("Unpublished client: stale discovery entry not deleted.")
		} else {
			c.log.Info("Unpublished client: deleted stale discovery entry.")
		}
		cancel()
	}
}
