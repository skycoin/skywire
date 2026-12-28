// Package dmsg pkg/dmsg/dmsg/entity_common.go c1-net-dmsg
package dmsg

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// discoveryEndpoint is one discovery to register with. AdvertisedAddr overrides the server
// address for it only, and PK identifies its inbound sessions.
type discoveryEndpoint struct {
	Client           disc.APIClient
	AdvertisedAddr   string
	AdvertisedAddrV6 string
	PK               cipher.PubKey
	// publishFailed is set while this endpoint lacks the entry last published.
	publishFailed atomic.Bool
}

// EntityCommon contains the common fields and methods for server and client entities.
type EntityCommon struct {
	// relay counts the streams this entity bridged and the bytes they carried.
	relay relayCounters

	lastUpdate atomic.Int64 // Timestamp (in unix seconds) of last update.

	// lastInbound is the last inbound stream time in unix nanos. atomic.Int64 guarantees the
	// alignment armv7 needs.
	lastInbound atomic.Int64

	pk cipher.PubKey
	sk cipher.SecKey
	// dc is the primary discovery, equal to discoveries[0].Client when that is non-empty.
	dc disc.APIClient
	// discoveries is the primary (first, mirrors c.dc) plus extras added by addDiscovery, in
	// order.
	discoveries   []*discoveryEndpoint
	discoveriesMx sync.RWMutex

	sessions   map[cipher.PubKey]*SessionCommon
	sessionsMx *sync.Mutex

	updateInterval time.Duration // Minimum duration between discovery entry updates.

	// noRegister disables publishing our entry. The entity still resolves peers and can be
	// dialed by anyone who knows its servers.
	noRegister bool
	// relayOnly: see Config.RelayOnly — publish only while server sessions exist.
	relayOnly bool

	// serverVersion overrides the advertised server Version "0.0.1". Set once in NewServer.
	serverVersion string

	// advertisedMx guards the advertised* fields, written by Serve* goroutines while the entry
	// loop reads them.
	advertisedMx sync.RWMutex

	// advertisedUDPAddr is the server's QUIC endpoint, set by ServeQUIC and published with
	// Protocol="quic" (#2607).
	advertisedUDPAddr string

	// advertisedWSAddr is the server's ws:// or wss:// URL, set by ServeWS. It does not change
	// Protocol.
	advertisedWSAddr string

	// advertisedWTAddr and advertisedWTCertHash are the WebTransport URL and cert hash that
	// browsers pin, set by ServeWebTransport.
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

	// entryPublishHook gets the accepted entry after each primary registration, so the visor can
	// mirror it over CXO, which this package cannot import.
	entryPublishHook atomic.Pointer[EntryPublishFunc]

	// cxoKeepaliveHealthyFn, when healthy on the same epoch, skips no-change HTTP
	// re-registration, since CXO heartbeats refresh the TTL. Changes still publish.
	cxoKeepaliveHealthyFn atomic.Pointer[CXOKeepaliveFunc]
	// lastUpdateEpoch is the keepalive epoch when lastUpdate was stamped.
	lastUpdateEpoch atomic.Uint64

	// peerSessionsFunc returns peer server sessions for mesh forwarding.
	// Only set on Server entities; nil for clients.
	peerSessionsFunc func() []*SessionCommon

	// forwardSessionsFunc lets a relaying client forward over its server sessions, ordered for
	// the destination. nil otherwise.
	forwardSessionsFunc func(dst cipher.PubKey) []*SessionCommon

	// relaySessionLookup finds an accepted relay session, so an attached destination is bridged
	// locally. nil on servers.
	relaySessionLookup func(pk cipher.PubKey) (*SessionCommon, bool)
	// forwardedFunc, if set, is told which peer carried a relayed request to
	// dst, so the next request for dst can try that peer first.
	forwardedFunc func(dst, peer cipher.PubKey)
	// forwardFailedFunc, if set, is told which peer failed to carry a relayed
	// request to dst, so it is not the first tried next time.
	forwardFailedFunc func(dst, peer cipher.PubKey)

	// These support inbound peer announcements: peerAnnounceAllowedFunc limits who may be filed
	// and promoteToPeerFunc files the session as a peer.
	acceptPeerAnnouncements bool
	peerAnnounceAllowedFunc func(remotePK cipher.PubKey) bool
	promoteToPeerFunc       func(remotePK cipher.PubKey, ses *SessionCommon)

	// maxRelayedStreams bounds peer-relayed streams and relayedStreams is the atomic live count.
	// Local client bridging is not counted.
	maxRelayedStreams int
	relayedStreams    atomic.Int64
	// relayPaused refuses every new relayed stream while set, whatever the cap.
	relayPaused  atomic.Bool
	relayShare   map[cipher.PubKey]int64
	relayShareMx sync.Mutex
	// relayRefused counts streams refused with ErrRelayCapacityReached (308), since a dialer
	// cannot tell that from the destination being down.
	relayRefused atomic.Int64

	// peerMiss holds destinations all peers recently lacked, so forwardViaPeer refuses them for
	// a growing pause (see peerMissRecord).
	peerMiss   map[cipher.PubKey]peerMissRecord
	peerMissMx sync.Mutex

	// acceptRelayedRequests admits client-session requests whose SrcAddr.PK is not the remote
	// key, charged to the relay slots.
	acceptRelayedRequests bool

	// lastPushedSrvPKs is the last delegated set pushed, used to skip redundant GET/PUT. Guarded
	// by pushedSrvPKsMx.
	lastPushedSrvPKs []cipher.PubKey
	pushedSrvPKsMx   sync.Mutex

	// dhtBootstrap marks a DHT full node (enable_dht), published in the entry so visors can
	// bootstrap from it.
	dhtBootstrap bool

	// entryNudge signals a session change. The update loop debounces bursts into one update.
	entryNudge chan struct{}
	// entryUpdateSem serializes discovery read-modify-write (#4086). It is a channel so waiting
	// honors context, unlike a mutex (#3157, #3168).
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

// NoListenerHits returns inbound requests rejected for no listener (error 306), by source PK
// and port, most recent first.
func (c *EntityCommon) NoListenerHits() []PortHit {
	return c.noListenerHits.snapshot()
}

// recordNoListenerHit notes one no-listener inbound request. Nil-safe.
func (c *EntityCommon) recordNoListenerHit(srcPK cipher.PubKey, dstPort uint16) {
	c.noListenerHits.record(srcPK, dstPort)
}

// addDiscovery adds a discovery with optional server addresses (v4, v6) and its server PK.
// Safe after Serve.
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

// setDiscoveryClients swaps each endpoint's client in place, keeping addresses and PKs.
// Extra clients are ignored.
func (c *EntityCommon) setDiscoveryClients(clients []disc.APIClient) {
	c.discoveriesMx.Lock()
	defer c.discoveriesMx.Unlock()
	for i, cl := range clients {
		if cl != nil && i < len(c.discoveries) {
			c.discoveries[i].Client = cl
		}
	}
	if len(c.discoveries) > 0 {
		c.dc = c.discoveries[0].Client
	}
	// Clear the pushed snapshot and nudge, or a swapped-in client never registers the unchanged
	// server set.
	c.pushedSrvPKsMx.Lock()
	c.lastPushedSrvPKs = nil
	c.pushedSrvPKsMx.Unlock()
	c.nudgeEntryUpdate()
}

// primaryDiscovery returns the client of the first discovery.
func (c *EntityCommon) primaryDiscovery() disc.APIClient {
	c.discoveriesMx.RLock()
	defer c.discoveriesMx.RUnlock()
	return c.dc
}

// extraDiscoveriesDue reports whether the discoveries after the first need their
// periodic update. The CXO feed keeps the entry alive only on the first one.
func (c *EntityCommon) extraDiscoveriesDue() bool {
	c.discoveriesMx.RLock()
	defer c.discoveriesMx.RUnlock()
	return len(c.discoveries) > 1 && !c.updatedWithin(c.updateInterval)
}

// snapshotDiscoveries returns a copy of the discovery list, empty before init.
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

// InboundSince reports whether a remote opened a stream since t, proof the server forwards
// to us. False only means no evidence.
func (c *EntityCommon) InboundSince(t time.Time) bool {
	ns := c.lastInbound.Load()
	return ns != 0 && ns > t.UnixNano()
}

// Logger obtains the logger.
func (c *EntityCommon) Logger() logging.FieldLogger { return c.log }

// SetLogger sets the internal logger.
// This should be called before we serve.
func (c *EntityCommon) SetLogger(log logging.FieldLogger) { c.log = log }

// SetDHTBootstrap marks the entry dht_bootstrap=true, so visors use this server to bootstrap
// DHT.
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

// forwardSessions returns sessions to forward to dst when not local, from peer servers or a
// relay's own sessions. nil means none.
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

// relayPeerShareDivisor caps one attached peer at maxRelayedStreams/4, so the first peer
// cannot starve the rest. Tune with dmsg.relay_max_streams.
const relayPeerShareDivisor = 4

// maxRelayedStreamsPerPeer is the per-peer cap, at least one, so a small budget does not
// refuse everything.
func (c *EntityCommon) maxRelayedStreamsPerPeer() int64 {
	share := int64(c.maxRelayedStreams) / relayPeerShareDivisor
	if share < 1 {
		return 1
	}
	return share
}

// tryAcquireRelaySlot reserves a global and per-peer slot, false if either is full or
// unconfigured. Pair each true with releaseRelaySlot.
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

// promoteToPeer files an announced inbound session as a peer for the reverse path. No-op
// when not configured.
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

// setSession installs dSes and closes any predecessor. Newest wins, since an old session is
// usually half-dead and would stall forwards.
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
		// Close outside sessionsMx, since Close does IO and can take other locks.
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

// delSession removes pk only if the stored session is dSes, so an evicted one cannot remove
// its replacement. nil deletes always.
func (c *EntityCommon) delSession(ctx context.Context, pk cipher.PubKey, dSes *SessionCommon) {
	if c.sessionRemove(pk, dSes) {
		c.sessionRemoved(ctx)
	}
}

// sessionRemove takes the session out of the map and reports whether it was there. The
// caller then owes a sessionRemoved.
func (c *EntityCommon) sessionRemove(pk cipher.PubKey, dSes *SessionCommon) bool {
	c.sessionsMx.Lock()
	defer c.sessionsMx.Unlock()
	cur, ok := c.sessions[pk]
	if !ok || (dSes != nil && cur != dSes) {
		return false
	}
	delete(c.sessions, pk)
	return true
}

// sessionRemoved runs the delete callback, which can do network IO.
func (c *EntityCommon) sessionRemoved(ctx context.Context) {
	c.sessionsMx.Lock()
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

// updateServerEntry updates the server entry on each discovery, with per-endpoint address
// overrides. With no address at all it skips.
func (c *EntityCommon) updateServerEntry(ctx context.Context, addr, addrV6 string, maxSessions int, authPassphrase string) (err error) {
	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("updateServerEntry: no discoveries configured")
	}

	// Release sessionsMx before any IO, since a dmsgfirst lookup dials over dmsg and streams
	// want the same mutex (PR #2443).
	c.sessionsMx.Lock()
	availableSessions := maxSessions - len(c.sessions)
	c.sessionsMx.Unlock()
	if availableSessions < 0 {
		availableSessions = 0
	}

	// Return the first error so the caller retries, without one failure hiding other successes.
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
		// A per-endpoint AdvertisedAddrV6 wins over addrV6. Empty keeps a v4-only entry.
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

// setAdvertisedWT records the WT URL, cert hash and next hash. Safe to call while the entry
// loop reads.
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

// updateServerEntryOnEndpoint does read-modify-write on one discovery. An empty addrV6
// leaves AddressV6 omitted.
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

	// The key is already a client, so add the server half, or the two roles can never share a
	// key.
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
	// Advertise the QUIC endpoint and Protocol "quic" when listening (#2607). Others use TCP.
	if advUDPAddr != "" {
		entry.Server.AddressUDP = advUDPAddr
		entry.Protocol = "quic"
		log = log.WithField("addr_udp", entry.Server.AddressUDP)
	}
	// Advertise the WS endpoint. It does not change Protocol, since WS runs the same stack.
	if advWSAddr != "" {
		entry.Server.AddressWS = advWSAddr
		log = log.WithField("addr_ws", entry.Server.AddressWS)
	}
	// Advertise the WT endpoint and cert hash, which browsers pin. Protocol is unchanged.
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
			// Skip nudges within entryUpdateMinInterval, since each re-registration costs a Noise
			// handshake. The timer publishes it later.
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

// isEntryNotFound matches the sentinel or message, as some clients stringify it. Other
// errors must not trigger a sequence 0 post, which gets 422.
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

	// Do not call recordUpdate() here. This posts no delegated servers, so stamping lastUpdate
	// would delay the real publish by a whole interval.
	var firstErr error
	for _, ep := range endpoints {
		_, lookupErr := ep.Client.Entry(ctx, c.pk)
		if lookupErr == nil {
			continue
		}
		// Only "not found" allows a sequence 0 post. Other errors are transient and would get 422,
		// so return them for retry.
		if !isEntryNotFound(lookupErr) {
			if firstErr == nil {
				firstErr = lookupErr
			}
			continue
		}
		entry := disc.NewClientEntry(c.pk, 0, srvPKs)
		entry.ClientType = clientType
		entry.Protocol = protocol
		if signErr := entry.Sign(c.sk); signErr != nil {
			if firstErr == nil {
				firstErr = signErr
			}
			continue
		}
		if postErr := ep.Client.PostEntry(ctx, entry); postErr != nil {
			if firstErr == nil {
				firstErr = postErr
			}
			continue
		}
	}
	return firstErr
}

// EntryPublishFunc receives a copy of the entry after each successful primary registration.
type EntryPublishFunc = func(*disc.Entry)

// SetEntryPublishHook sets or clears (nil) the post-registration callback. It runs on the
// update goroutine, so it must not block.
func (c *EntityCommon) SetEntryPublishHook(fn EntryPublishFunc) {
	if fn == nil {
		c.entryPublishHook.Store(nil)
		return
	}
	c.entryPublishHook.Store(&fn)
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
	// Gated here so every publish path is covered, including the first-session and nudge ones.
	if c.noRegister {
		return nil
	}

	endpoints := c.snapshotDiscoveries()
	if len(endpoints) == 0 {
		return errors.New("updateClientEntry: no discoveries configured")
	}

	// Release sessionsMx before IO, since a dmsgfirst discovery dials over dmsg and takes it
	// again on this goroutine.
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

	// Skip GET and PUT if the set is unchanged and no timer update is due, or reconnect storms
	// overload discovery.
	c.pushedSrvPKsMx.Lock()
	lastPushed := c.lastPushedSrvPKs
	c.pushedSrvPKsMx.Unlock()
	if c.relayOnly && len(srvPKs) == 0 {
		// A relay-only client has no servers to name, so delete the old entry. Peers reach it over
		// skynet.
		if len(lastPushed) > 0 {
			c.deleteOwnEntry(ctx)
			c.pushedSrvPKsMx.Lock()
			c.lastPushedSrvPKs = []cipher.PubKey{}
			c.pushedSrvPKsMx.Unlock()
		}
		return nil
	}
	extrasDue := c.extraDiscoveriesDue()
	failedBefore := slices.ContainsFunc(endpoints, func(ep *discoveryEndpoint) bool { return ep.publishFailed.Load() })
	if _, due := c.updateIsDue(); !due && !extrasDue && !failedBefore && lastPushed != nil && cipher.SamePubKeys(srvPKs, lastPushed) {
		return nil
	}

	// Force the first non-empty publish even if the read matches (see mustPublish).
	mustPublish := lastPushed == nil && len(srvPKs) > 0

	var firstErr error
	anyOK := false
	// Re-check shutdown before IO, or a PutEntry after Close's delEntry leaves a zombie entry
	// (#3145).
	if isClosed(done) {
		return nil
	}

	// Serialize read-modify-write or one publisher gets 422 (#4086). It honors ctx and done
	// (#3157, #3168). sem is nil in tests.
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
		must := mustPublish || ep.publishFailed.Load() || (i > 0 && extrasDue)
		entry, updateErr := c.updateClientEntryOnEndpoint(ctx, ep, clientType, srvPKs, must)
		ep.publishFailed.Store(updateErr != nil)
		if updateErr != nil {
			if firstErr == nil {
				firstErr = updateErr
			}
			c.log.WithError(updateErr).Debug("client entry update failed for discovery; will retry next tick")
			continue
		}
		anyOK = true
		// Mirror only the primary's entry to CXO, since sequences are per discovery. nil means
		// nothing was written.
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

// updateClientEntryOnEndpoint registers on one discovery, returning the accepted entry, or
// nil if unchanged. mustPublish forces the PUT, as reads may be synthesized.
func (c *EntityCommon) updateClientEntryOnEndpoint(ctx context.Context, ep *discoveryEndpoint, clientType string, srvPKs []cipher.PubKey, mustPublish bool) (*disc.Entry, error) {
	entry, err := ep.Client.Entry(ctx, c.pk)
	if err != nil {
		// Register sequence 0 only when truly absent. A transient lookup failure would get 422, so
		// retry later.
		if !isEntryNotFound(err) {
			return nil, err
		}
		entry = disc.NewClientEntry(c.pk, 0, srvPKs)
		entry.ClientType = clientType
		if err := entry.Sign(c.sk); err != nil {
			return nil, err
		}
		if err := ep.Client.PostEntry(ctx, entry); err != nil {
			return nil, err
		}
		return entry, nil
	}

	// The key is already a server, so add the client half. A fresh sequence 0 entry would be
	// rejected.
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
	c.log.WithField("entry", entry).Debug("Updating entry.")
	if err := ep.Client.PutEntry(ctx, c.sk, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// entryUpdateDebounce batches session changes. 1s coalesces the startup burst and keeps dead
// servers listed only briefly.
const entryUpdateDebounce = 1 * time.Second

// entryUpdateMinInterval spaces nudge-driven server re-registrations, since churn would
// otherwise storm the discovery with handshakes.
const entryUpdateMinInterval = 10 * time.Second

// entryUpdateAttemptTimeout bounds one update, since a stuck dmsg-HTTP PUT would hang the
// loop forever.
const entryUpdateAttemptTimeout = 30 * time.Second

// entryUpdateMinBackoff and entryUpdateMaxBackoff bound the retry backoff after a failed
// publish.
const (
	entryUpdateMinBackoff = time.Second
	entryUpdateMaxBackoff = 30 * time.Second
)

// entryUpdateMaxFastRetries caps failures on backoff (about 2 minutes), so a down discovery
// is not hammered every 30s.
const entryUpdateMaxFastRetries = 8

// entryFailureBackoff is exponential in consecutiveFailures, clamped to
// entryUpdateMaxBackoff.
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
	// A noRegister client never runs this loop, and the log says so.
	if c.noRegister {
		c.log.Debug("Discovery registration disabled; not publishing a client entry.")
		return
	}
	t := time.NewTimer(c.updateInterval)
	defer t.Stop()

	// runUpdate runs updateClientEntry with a per-attempt timeout and reports success.
	runUpdate := func(label string) bool {
		callCtx, cancel := context.WithTimeout(ctx, entryUpdateAttemptTimeout)
		defer cancel()
		if err := c.updateClientEntry(callCtx, done, clientType); err != nil {
			c.log.WithError(err).Warnf("Failed to update discovery entry (%s).", label)
			return false
		}
		return true
	}

	// rearm resets the timer to updateInterval on success or to a short backoff on failure.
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
			// The due gate applies only to periodic ticks, or it drops retries (#3829, #3168). Retries
			// are capped at entryUpdateMaxFastRetries.
			if consecutiveFailures == 0 || consecutiveFailures > entryUpdateMaxFastRetries {
				if _, due := c.updateIsDue(); !due && !c.extraDiscoveriesDue() {
					// Keep checking each updateInterval, so an unhealthy or new CXO epoch re-registers over
					// HTTP.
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
		if delErr := c.delSignedEntry(ctx, ep.Client, entry); delErr != nil && firstErr == nil {
			firstErr = delErr
		}
	}
	return firstErr
}

// delSignedEntry deletes this entity's entry. It signs a new iteration, which
// proves to the discovery that the request comes from the holder of the key.
func (c *EntityCommon) delSignedEntry(ctx context.Context, client disc.APIClient, entry *disc.Entry) error {
	entry.Sequence++
	entry.Timestamp = time.Now().UnixNano()
	if err := entry.Sign(c.sk); err != nil {
		return err
	}
	return client.DelEntry(ctx, entry)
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

// Update interval helpers.

func (c *EntityCommon) updateIsDue() (lastUpdate time.Time, due bool) {
	lastUpdate = time.Unix(0, c.lastUpdate.Load())
	if c.cxoKeepsEntryAlive() {
		return lastUpdate, false
	}
	return lastUpdate, time.Since(lastUpdate) >= c.updateInterval
}

// CXOKeepaliveFunc reports whether CXO keeps the entry alive, and the subscription epoch,
// which changes on a new conn.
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

// SetCXOKeepaliveHealthyFunc sets or clears (nil) the CXO health predicate. Safe with the
// update loop running.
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

// nudgeEntryUpdate asks the loop to refresh the entry without blocking.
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

// deleteOwnEntry removes our entry, so a now unpublished client does not advertise old
// servers. Best effort.
func (c *EntityCommon) deleteOwnEntry(ctx context.Context) {
	for _, ep := range c.snapshotDiscoveries() {
		callCtx, cancel := context.WithTimeout(ctx, entryUpdateAttemptTimeout)
		entry, err := ep.Client.Entry(callCtx, c.pk)
		if err != nil || entry == nil {
			cancel()
			continue
		}
		if err := c.delSignedEntry(callCtx, ep.Client, entry); err != nil {
			c.log.WithError(err).Debug("Unpublished client: stale discovery entry not deleted.")
		} else {
			c.log.Info("Unpublished client: deleted stale discovery entry.")
		}
		cancel()
	}
}
