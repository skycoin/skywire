// Package dmsg pkg/dmsg/dmsg/client_dial.go c1-net-dmsg
package dmsg

import (
	"context"
	"fmt"
	"math"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/netutil"
)

// Listen listens on a given dmsg port.
func (ce *Client) Listen(port uint16) (*Listener, error) {
	lis := newListener(ce.porter, Addr{PK: ce.pk, Port: port}, ce.markInbound)
	lis.traffic = &ce.traffic
	ok, doneFn := ce.porter.Reserve(port, lis)
	if !ok {
		lis.close()
		return nil, ErrPortOccupied
	}
	localListeners.Store(lis.addr, lis)
	lis.addCloseCallback(func() {
		localListeners.CompareAndDelete(lis.addr, lis)
		doneFn()
	})
	return lis, nil
}

// localListeners holds every listener of the dmsg clients in this process.
var localListeners sync.Map // Addr -> *Listener

// LocalListener returns the listener a dmsg client in this process holds on
// addr, so a host visor can hand a service a connection it took in itself.
func LocalListener(addr Addr) (*Listener, bool) {
	v, ok := localListeners.Load(addr)
	if !ok {
		return nil, false
	}
	return v.(*Listener), true
}

// Dial wraps DialStream to output net.Conn instead of *Stream.
func (ce *Client) Dial(ctx context.Context, addr Addr) (net.Conn, error) {
	return ce.DialStream(ctx, addr)
}

// DialStream dials to a remote client entity with the given address.
func (ce *Client) DialStream(ctx context.Context, addr Addr) (*Stream, error) {
	// Fast-fail inside a destination's failure-backoff window (see
	// Client.dialFail): a persistently unreachable destination otherwise costs
	// every periodic caller the full dial ladder — stream attempts across all
	// existing sessions plus new-session noise handshakes — every tick.
	if failErr, backing := ce.dialFailFastCheck(ctx, addr); backing {
		return nil, failErr
	}

	// lastCause carries the most informative per-attempt failure seen while
	// walking the dial ladder. Every phase has a specific reason for failing
	// (a destination with no listener, a server that cannot forward, a
	// refused TCP connection) and the ladder then collapses all of them into
	// ErrCannotConnectToDelegated. Returning that bare code told operators
	// only that everything failed, never why: a --direct dial that died
	// because the destination's dmsg server had stopped listening reported
	// "cannot connect to delegated server", which reads as a problem with
	// the delegated servers themselves. Carry the cause out with the code.
	var lastCause error

	// Relay first. The visor nominated these peers to carry this client's dmsg
	// traffic, and a relay resolves the destination and forwards to its servers
	// itself — so it goes before the discovery lookup (the deployment services
	// have no client entry and would otherwise take the connected-servers
	// fallback), before the cached route, and before any server session.
	if relaySessions := ce.sortedRelaySessions(); len(relaySessions) > 0 && !ce.relayDialSkipped(addr.PK) {
		stream, ok, cause := ce.sequentialPhaseDial(ctx, addr, relaySessions, len(relaySessions))
		noteDialCause(&lastCause, cause)
		if ok {
			ce.dialFailClear(addr)
			return stream, nil
		}
		// The relay could not reach this destination (its servers may predate
		// #4703): leave it out of the ladder for this destination for a while
		// so the server phases are not delayed by the same failure each time.
		ce.noteRelayDialFailure(addr.PK)
	}

	entry, discErr := ce.getClientEntryCached(ctx, addr.PK)
	if discErr != nil {
		// Discovery lookup failed. For direct clients or when the destination
		// doesn't register in discovery, try all connected servers as forwarders.
		// Only attempt if context has enough remaining time to avoid races.
		if ctx.Err() == nil && ce.hasEnoughTimeForFallback(ctx) {
			// Name the destination. Without it this line says only that "a lookup
			// failed", which is undiagnosable in aggregate: the deployment services
			// are not registered as client entries — they are reached through seeded
			// delegated-server entries — so every dial to one logs this and then
			// succeeds via the fallback. Telling those apart from a genuinely
			// unreachable peer requires knowing which PK was being dialed.
			ce.log.WithError(discErr).WithField("remote_pk", addr.PK.Hex()).
				Debug("Discovery lookup failed, trying connected servers")
			// Use a separate context with enough budget for multiple servers.
			// Each server attempt takes up to HandshakeTimeout (5s), so budget
			// for all connected sessions (typically 6) plus a small margin.
			// The old code used a single HandshakeTimeout which only allowed
			// trying the first (lowest latency) server — if the destination's
			// direct client was on a different server, it was never reached.
			fallbackCtx, fallbackCancel := context.WithTimeout(ctx, 6*HandshakeTimeout)
			defer fallbackCancel()
			stream, err := ce.dialViaConnectedServers(fallbackCtx, addr)
			if err == nil {
				ce.dialFailClear(addr)
				return stream, nil
			}
		}
		// Opt-in last resort: the destination is in no discovery and was never
		// seeded, so nothing named a server for it. Sweep every server.
		if serverSweepEnabled(ctx) {
			if stream, sErr := ce.sweepNewSessions(ctx, addr); sErr == nil {
				ce.dialFailClear(addr)
				return stream, nil
			}
		}
		if ctx.Err() == nil {
			ce.dialFailRecord(addr, discErr)
		}
		return nil, discErr
	}

	// Phase 0: Try cached route first (server that last successfully reached this destination).
	if cachedSrvPK, ok := ce.getCachedRoute(addr.PK); ok {
		if dSes, ok := ce.clientSession(ce.porter, cachedSrvPK); ok {
			stream, err := dSes.DialStream(ctx, addr)
			if err != nil {
				ce.log.WithError(err).WithField("server", cachedSrvPK).
					Debug("DialStream failed via cached route, evicting")
				ce.evictCachedRoute(addr.PK)
			} else {
				ce.dialFailClear(addr)
				return stream, nil
			}
		} else {
			// Session no longer exists, evict stale route.
			ce.evictCachedRoute(addr.PK)
		}
	}

	// Phase 1 and 2 try existing sessions to the client's already-
	// connected servers. Since PR #2301 auto-releases ephemeral ports
	// on terminal Read/Write errors, a failed dial frees its port
	// immediately — there is no longer a port-exhaustion reason to
	// cap these phases aggressively. We use a generous cap here so
	// small deployments (~6 dmsg servers) try every session before
	// giving up, but large networks still bound the total work.
	//
	// The prior cap of 2 caused persistent route-setup failures when
	// a destination's discovery entry was stale (listed delegated
	// servers it wasn't actually on): phase 1 would hit the listed
	// servers, fail, and phase 2's first two latency-sorted picks
	// would often miss the server the destination was actually on.
	const maxPerExistingPhase = 16
	// Phase 3 (establishing new sessions to delegated servers) is
	// more expensive since each attempt does a full noise handshake,
	// so it still uses the tighter cap.
	const maxPerNewPhase = 2

	// Phase 1: Iterate the target's delegated-server sessions
	// serially. Each attempt is bounded by the stream-level
	// HandshakeTimeout (5s) via SetDeadline, NOT a derived
	// per-attempt ctx — see sequentialPhaseDial's doc and the
	// DialStream watcher comment in client_session.go for why
	// deriving a shorter ctx races the handshake and orphans
	// streams in the destination's accept queue.
	//
	// Why sequential rather than parallel: a parallel race opens N
	// yamux streams on the destination's listener simultaneously, then
	// cancels N-1 losers. The destination's listener accepts the
	// loser streams into its accept queue before they can be
	// canceled, leaving orphan streams that subsequent AcceptStream
	// calls consume — breaking any caller that expects consecutive
	// dials to produce consecutive, usable streams (the exact failure
	// mode of TestMultiServerStreams).
	delegatedSessions := ce.sortedDelegatedSessions(entry.Client.DelegatedServers)
	stream, ok, cause := ce.sequentialPhaseDial(ctx, addr, delegatedSessions, maxPerExistingPhase)
	noteDialCause(&lastCause, cause)
	if ok {
		ce.dialFailClear(addr)
		return stream, nil
	}

	// Phase 2: Iterate other existing sessions (mesh path — already
	// connected, no new handshake). If servers are meshed, our server
	// forwards the request to the target's server. Sorted by latency.
	// Skips negative-cached pairs.
	meshSessions := ce.sortedMeshSessions(entry.Client.DelegatedServers)
	stream, ok, cause = ce.sequentialPhaseDial(ctx, addr, meshSessions, maxPerExistingPhase)
	noteDialCause(&lastCause, cause)
	if ok {
		ce.dialFailClear(addr)
		return stream, nil
	}

	// Phase 3: Last resort: establish new sessions to the target's delegated servers.
	for i, srvPK := range entry.Client.DelegatedServers {
		if i >= maxPerNewPhase {
			break
		}
		dSes, err := ce.EnsureAndObtainSession(ctx, srvPK)
		if err != nil {
			noteDialCause(&lastCause, err)
			continue
		}
		stream, err := dSes.DialStream(ctx, addr)
		if err != nil {
			ce.log.WithError(err).WithField("server", srvPK).
				Debug("DialStream failed via new session, trying next server")
			noteDialCause(&lastCause, err)
			continue
		}
		ce.setCachedRoute(addr.PK, srvPK)
		ce.dialFailClear(addr)
		return stream, nil
	}

	// Opt-in last resort: the entry named servers but none of them worked — a
	// stale entry listing servers the destination has since left. Sweep the rest.
	if serverSweepEnabled(ctx) {
		if stream, sErr := ce.sweepNewSessions(ctx, addr); sErr == nil {
			ce.dialFailClear(addr)
			return stream, nil
		}
	}

	// The whole ladder failed. Skip recording when the CALLER's context ran
	// out (its short deadline says nothing about the destination — recording
	// it would fast-fail other callers with healthy budgets).
	if ctx.Err() == nil {
		ce.dialFailRecord(addr, dialLadderErr(lastCause))
	}
	return nil, dialLadderErr(lastCause)
}

// noteDialCause keeps the FIRST non-nil per-attempt failure seen while
// walking the dial ladder. First rather than last: the earliest phase is
// the one whose sessions were most likely to be the right path, so its
// reason describes the destination better than a later phase's does.
func noteDialCause(dst *error, cause error) {
	if dst == nil || cause == nil || *dst != nil {
		return
	}
	*dst = cause
}

// dialLadderErr is what a fully-exhausted dial ladder returns: the same 202
// code every caller already matches on, carrying the per-attempt cause so
// the reason is not lost. errors.Is(err, ErrCannotConnectToDelegated) still
// holds — Error.Is matches on the code, not on the wrapped chain.
func dialLadderErr(cause error) error {
	if cause == nil {
		return ErrCannotConnectToDelegated
	}
	return ErrCannotConnectToDelegated.Wrap(cause)
}

// getClientEntryCached returns a client entry. Resolution order:
//  1. Entry cache (instant, in-memory)
//  2. DHT lookup (instant if entry is in local store, no network)
//  3. HTTP discovery (network round-trip)
//
// The entryCache is shared with the server-entry resolution path
// (Client.resolveServerEntry, populated by SeedEntryCache for
// configured dmsg servers — see dmsgc.New). A cached entry's kind
// (Client vs Server) is determined by which fields are populated, so
// when callers expect a client entry but the cache happens to hold a
// server entry for that PK (e.g. DHT bootstrap dialing a dmsg server
// PK as if it were a peer), we must treat it as a miss and fall
// through to the discovery path — getClientEntry will return
// ErrDiscEntryIsNotClient, matching the pre-cache behavior. Without
// this guard, DialStream returns a nil-Client entry and segfaults
// dereferencing entry.Client.DelegatedServers at line 110.
func (ce *Client) getClientEntryCached(ctx context.Context, clientPK cipher.PubKey) (*disc.Entry, error) {
	if entry, ok := ce.getCachedEntry(clientPK); ok && entry != nil && entry.Client != nil {
		ce.LookupCacheHits.Add(1)
		return entry, nil
	}
	// Injected resolvers first: they answer from local state, so they cost no
	// network round-trip at all. See EntryResolver.
	if entry, name, ok := ce.resolveViaResolvers(ctx, clientPK); ok {
		ce.LookupResolverHits.Add(1)
		ce.log.WithField("resolver", name).WithField("remote_pk", clientPK.Hex()).
			Debug("Resolved client entry locally; skipping the discovery lookup")
		ce.setCachedEntry(clientPK, entry)
		return entry, nil
	}
	entry, err := getClientEntry(ctx, ce.primaryDiscovery(), clientPK)
	if err != nil {
		ce.LookupHTTPMisses.Add(1)
		// Stale-if-error: see entryStaleMaxAge.
		if stale, ok := ce.getStaleEntry(clientPK, entryStaleMaxAge); ok && stale.Client != nil {
			ce.LookupStaleHits.Add(1)
			ce.log.WithError(err).WithField("remote_pk", clientPK.Hex()).
				Debug("Discovery lookup failed; dialing with the expired cached entry")
			return stale, nil
		}
		return nil, err
	}
	ce.LookupHTTPHits.Add(1)
	ce.setCachedEntry(clientPK, entry)
	return entry, nil
}

// sequentialPhaseDial iterates sessions in order. The parent ctx is
// passed straight through to each session.DialStream — the session
// bounds the handshake itself via HandshakeTimeout (5s, set via
// SetDeadline on the underlying stream). Do NOT derive a shorter
// per-attempt context here: the session's DialStream watcher fires
// ctx.Done() mid-handshake, and even though the watcher/defer
// mutex converts that into a clean (nil, err) return, the handshake
// REQUEST has already reached the destination and been introduced
// into its listener accept queue. Closing the dial-side stream
// propagates FIN through the server bridge to the destination,
// leaving a dead stream in the destination's accept buffer that
// subsequent AcceptStream calls dequeue — manifesting as EOF on
// read for unrelated streams. This is the exact failure mode of
// TestConcurrentStreams under -race; see the commit that added
// this comment for the full bisect.
//
// On success it updates the route cache. Returns (stream, true) on
// success, (nil, false) if every attempt failed or the pool was empty.
//
// Sequential rather than parallel because parallel racing opens N
// yamux streams on the destination simultaneously and leaves N-1
// orphan streams in the destination's accept queue after cancellation
// — same failure mode but from a different angle (the exact failure
// mode of TestMultiServerStreams).
func (ce *Client) sequentialPhaseDial(ctx context.Context, addr Addr, sessions []ClientSession, cap int) (*Stream, bool, error) {
	tried := 0
	var cause error
	for _, s := range sessions {
		if tried >= cap {
			break
		}
		if ctx.Err() != nil {
			return nil, false, cause
		}
		tried++

		stream, err := s.DialStream(ctx, addr)
		if err != nil {
			ce.log.WithError(err).WithField("server", s.RemotePK()).
				Debug("DialStream failed, trying next session")
			noteDialCause(&cause, err)
			continue
		}
		ce.setCachedRoute(addr.PK, s.RemotePK())
		return stream, true, nil
	}
	return nil, false, cause
}

// sortedDelegatedSessions returns existing sessions to the given delegated servers,
// sorted by ascending latency (lowest ping first).
func (ce *Client) sortedDelegatedSessions(delegatedServers []cipher.PubKey) []ClientSession {
	var sessions []ClientSession
	for _, srvPK := range delegatedServers {
		if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
			sessions = append(sessions, dSes)
		}
	}
	sortSessionsByLatency(sessions)
	return sessions
}

// sortedMeshSessions returns all sessions NOT in the delegated list,
// sorted by ascending latency.
func (ce *Client) sortedMeshSessions(delegatedServers []cipher.PubKey) []ClientSession {
	var sessions []ClientSession
	for _, ses := range ce.allClientSessions(ce.porter) {
		if hasPK(delegatedServers, ses.RemotePK()) {
			continue
		}
		if ses.carrier == CarrierSkynet {
			continue // relay sessions are DialStream's phase 0, not a mesh path
		}
		sessions = append(sessions, ses)
	}
	sortSessionsByLatency(sessions)
	return sessions
}

// sortSessionsByLatency sorts sessions by last measured ping latency
// (ascending). Sessions with no measurement (0) are sorted last, and sessions
// whose pings are FAILING sort behind all of them.
//
// The failing ones need saying because latency alone hides them: a session
// records its last SUCCESSFUL round-trip, so a server that has since stopped
// answering keeps whatever fast number it last posted and sorts first — the
// sickest server in the set, picked ahead of every healthy one.
//
// That used to be masked: the ping loop closed such a session outright, so it
// left the list rather than sorting badly within it. It no longer does when
// the session is carrying traffic (see decideReap), which is right — a call
// on it should not be hung up — but it means the demotion has to be done
// here instead, or a client would keep routing NEW dials through a server it
// already knows is failing them.
//
// The bar is pingDeadThreshold, not one failure: a single miss is the
// transient the threshold already exists to absorb, and reordering on it
// would just shuffle the list for noise.
func sortSessionsByLatency(sessions []ClientSession) {
	sort.Slice(sessions, func(i, j int) bool {
		failingI := sessions[i].PingFails() >= pingDeadThreshold
		failingJ := sessions[j].PingFails() >= pingDeadThreshold
		if failingI != failingJ {
			return !failingI
		}
		pi := sessions[i].LastPing()
		pj := sessions[j].LastPing()
		// Treat 0 (unmeasured) as maximum latency.
		if pi == 0 {
			pi = math.MaxInt64
		}
		if pj == 0 {
			pj = math.MaxInt64
		}
		return pi < pj
	})
}

// hasEnoughTimeForFallback checks if the context has at least 10 seconds remaining.
// Short-lived contexts (e.g. test timeouts) skip the fallback to avoid races.
func (ce *Client) hasEnoughTimeForFallback(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return true // no deadline = unlimited time
	}
	return time.Until(deadline) > 10*time.Second
}

// dialViaConnectedServers tries all connected server sessions as forwarders.
// Used when the destination PK is not registered in discovery (e.g. direct clients).
// If the destination PK matches a connected server, that server is tried FIRST —
// its direct client is connected to itself, so forwarding is guaranteed to work
// if the direct client is running.
func (ce *Client) dialViaConnectedServers(ctx context.Context, addr Addr) (*Stream, error) {
	sessions := ce.allClientSessions(ce.porter)
	sortSessionsByLatency(sessions)

	// Prioritize the session to the destination PK itself — if the visor
	// is connected to the server whose services it wants to reach, that
	// server can forward to its own direct client immediately.
	for i, ses := range sessions {
		if ses.RemotePK() == addr.PK && i > 0 {
			sessions[0], sessions[i] = sessions[i], sessions[0]
			break
		}
	}

	for _, ses := range sessions {
		if ctx.Err() != nil {
			return nil, ErrCannotConnectToDelegated
		}
		// Use a per-attempt timeout derived from the parent context.
		// This prevents races when the parent context cancels mid-handshake.
		dialCtx, dialCancel := context.WithTimeout(ctx, HandshakeTimeout)
		stream, err := ses.DialStream(dialCtx, addr)
		dialCancel()
		if err != nil {
			ce.log.WithError(err).WithField("server", ses.RemotePK()).
				Debug("DialStream failed via connected server, trying next")
			continue
		}
		ce.setCachedRoute(addr.PK, ses.RemotePK())
		return stream, nil
	}

	return nil, ErrCannotConnectToDelegated
}

// LookupIPGeo dials a dmsg-server for both the client's public IP
// and its geolocation in a single round-trip. Falls through to
// dmsg-servers exactly like LookupIP — first a session-mate, then
// any delegated server. Older dmsg-servers without a geo lookup
// configured return GeoCountry="" — the caller should fall back to
// a local geoip lookup in that case.
func (ce *Client) LookupIPGeo(ctx context.Context, servers []cipher.PubKey) (StreamResponse, error) {
	cancellabelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if servers == nil {
		entries, err := ce.discoverServers(cancellabelCtx, true)
		if err != nil {
			return StreamResponse{}, err
		}
		for _, entry := range entries {
			servers = append(servers, entry.Static)
		}
	}

	// Already-connected sessions first.
	for _, srvPK := range servers {
		if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
			resp, err := dSes.LookupIPGeo(Addr{PK: dSes.RemotePK(), Port: 1})
			if err != nil {
				ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to dial server for IP+geo.")
				continue
			}
			if ce.conf.ClientType == "test" {
				return resp, nil
			}
			if !netutil.IsPublicIP(resp.IP) {
				ce.log.WithField("server_pk", srvPK).WithField("ip", resp.IP.String()).Warn("Received non-public IP address from dmsg server, trying other servers.")
				continue
			}
			return resp, nil
		}
	}

	// Otherwise dial a delegated server.
	for _, srvPK := range servers {
		_, hadBefore := ce.clientSession(ce.porter, srvPK)
		dSes, err := ce.EnsureAndObtainSession(ctx, srvPK)
		if err != nil {
			continue
		}
		resp, err := dSes.LookupIPGeo(Addr{PK: dSes.RemotePK(), Port: 1})
		if err != nil {
			ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to dial server for IP+geo.")
			ce.closeIfDialed(srvPK, dSes, hadBefore)
			continue
		}
		ce.closeIfDialed(srvPK, dSes, hadBefore)
		if ce.conf.ClientType == "test" {
			return resp, nil
		}
		if !netutil.IsPublicIP(resp.IP) {
			ce.log.WithField("server_pk", srvPK).WithField("ip", resp.IP.String()).Warn("Received non-public IP address from dmsg server, trying other servers.")
			continue
		}
		return resp, nil
	}

	return StreamResponse{}, ErrCannotConnectToDelegated
}

// LookupIP dials dmsg servers for the public IP of the client.
func (ce *Client) LookupIP(ctx context.Context, servers []cipher.PubKey) (net.IP, error) {
	ip, _, err := ce.LookupIPProof(ctx, servers)
	return ip, err
}

// LookupIPProof is LookupIP that also returns the server's signed answer.
func (ce *Client) LookupIPProof(ctx context.Context, servers []cipher.PubKey) (net.IP, IPProof, error) {

	cancellabelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if servers == nil {
		entries, err := ce.discoverServers(cancellabelCtx, true)
		if err != nil {
			return nil, IPProof{}, err
		}
		for _, entry := range entries {
			servers = append(servers, entry.Static)
		}
	}

	// Range client's delegated servers.
	// See if we are already connected to a delegated server.
	for _, srvPK := range servers {
		if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
			ip, proof, err := dSes.LookupIPProof(Addr{PK: dSes.RemotePK(), Port: 1})
			if err != nil {
				ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to dial server for IP.")
				continue
			}

			// If the client is test client then ignore Public IP check
			if ce.conf.ClientType == "test" {
				return ip, proof, nil
			}

			// Check if the IP is public, if not try other servers
			if !netutil.IsPublicIP(ip) {
				ce.log.WithField("server_pk", srvPK).WithField("ip", ip.String()).Warn("Received non-public IP address from dmsg server, trying other servers.")
				continue
			}
			return ip, proof, nil
		}
	}

	// Range client's delegated servers.
	// Attempt to connect to a delegated server.
	// And Close it after getting the IP.
	for _, srvPK := range servers {
		_, hadBefore := ce.clientSession(ce.porter, srvPK)
		dSes, err := ce.EnsureAndObtainSession(ctx, srvPK)
		if err != nil {
			continue
		}
		ip, proof, err := dSes.LookupIPProof(Addr{PK: dSes.RemotePK(), Port: 1})
		if err != nil {
			ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to dial server for IP.")
			ce.closeIfDialed(srvPK, dSes, hadBefore)
			continue
		}
		ce.closeIfDialed(srvPK, dSes, hadBefore)

		// If the client is test client then ignore Public IP check
		if ce.conf.ClientType == "test" {
			return ip, proof, nil
		}

		// Check if the IP is public, if not try other servers
		if !netutil.IsPublicIP(ip) {
			ce.log.WithField("server_pk", srvPK).WithField("ip", ip.String()).Warn("Received non-public IP address from dmsg server, trying other servers.")
			continue
		}
		return ip, proof, nil
	}

	return nil, IPProof{}, ErrCannotConnectToDelegated
}

// LookupIPsByFamily iterates the client's connected dmsg sessions,
// calls LookupIP on each, and collects ONE public IP per family.
// Used by the visor to learn BOTH its IPv4 and IPv6 public addresses
// when its dmsg-client has sessions over both families — typically
// because at least one dmsg-server has AddressV6 set (Phase 2a) and
// Phase 3's happy-eyeballs dialed it via IPv6.
//
// Each returned IP is validated via netutil.IsPublicIP; non-public
// values are skipped. Iteration stops once both families are
// populated; if only one is available, the other return value is nil.
// Both nil indicates no public IPs could be learned (no sessions, or
// all sessions returned non-public addresses).
//
// This is family-aware in the SOURCE direction (the visor's own IP
// observed by each dmsg-server). The session's outbound family — v4
// or v6 — determines what LookupIP returns for that session. A
// dual-stack visor with a v6-dmsg-server session AND a v4-dmsg-server
// session learns both addresses in a single iteration. Phase 2c uses
// these to populate LocalAddresses.PublicIP / PublicIPv6 declared
// fields in AR bind payloads, so the AR can register both family
// records even when reached via a dmsg-bridge that hides the visor's
// actual source family.
func (ce *Client) LookupIPsByFamily(_ context.Context) (v4, v6 net.IP) {
	sessions := ce.AllSessions()
	if len(sessions) == 0 {
		return nil, nil
	}
	testMode := ce.conf != nil && ce.conf.ClientType == "test"
	for _, s := range sessions {
		if v4 != nil && v6 != nil {
			break
		}
		ip, err := s.LookupIP(Addr{PK: s.RemotePK(), Port: 1})
		if err != nil || ip == nil {
			continue
		}
		if !testMode && !netutil.IsPublicIP(ip) {
			continue
		}
		if ip.To4() != nil {
			if v4 == nil {
				v4 = ip
			}
		} else {
			if v6 == nil {
				v6 = ip
			}
		}
	}
	return v4, v6
}

// AllStreams returns all the streams of the current client.
func (ce *Client) AllStreams() (out []*Stream) {
	fn := func(port uint16, pv netutil.PorterValue) (next bool) { //nolint
		if str, ok := pv.Value.(*Stream); ok {
			out = append(out, str)
			return true
		}

		for _, v := range pv.Children {
			if str, ok := v.(*Stream); ok {
				out = append(out, str)
			}
		}
		return true
	}

	ce.porter.RangePortValuesAndChildren(fn)
	return out
}

// AllEntries returns all the entries registered in discovery
func (ce *Client) AllEntries(ctx context.Context) (entries []string, err error) {
	err = netutil.NewDefaultRetrier(ce.log).Do(ctx, func() error {
		entries, err = ce.primaryDiscovery().AllEntries(ctx)
		return err
	})
	return entries, err
}

// AllVisorEntries returns all the entries registered in discovery that are visor
func (ce *Client) AllVisorEntries(ctx context.Context) (entries []string, err error) {
	err = netutil.NewDefaultRetrier(ce.log).Do(ctx, func() error {
		entries, err = ce.primaryDiscovery().AllEntries(ctx)
		return err
	})
	return entries, err
}

// ConnectedServersPK returns the keys of the dmsg servers this client holds a
// session with. Relay sessions (CarrierSkynet) go to visors, not servers, and
// are listed by ConnectedRelaysPK instead.
func (ce *Client) ConnectedServersPK() []string {
	sessions := ce.allClientSessions(ce.porter)
	pks := make([]string, 0, len(sessions))
	for _, s := range sessions {
		if s.carrier != CarrierSkynet {
			pks = append(pks, s.RemotePK().String())
		}
	}
	return pks
}

// ConnectedRelaysPK returns the keys of the visors this client is attached to
// as a relay (sessions over CarrierSkynet).
func (ce *Client) ConnectedRelaysPK() []string {
	pks := []string{}
	for _, s := range ce.sortedRelaySessions() {
		pks = append(pks, s.RemotePK().String())
	}
	return pks
}

// ConnectionsSummary associates connected clients, and the servers that connect such clients.
// Key: Client PK, Value: Slice of Server PKs
type ConnectionsSummary map[cipher.PubKey][]cipher.PubKey

// ConnectionsSummary returns a summary of all connected clients, and the associated servers that connect them.
func (ce *Client) ConnectionsSummary() ConnectionsSummary {
	streams := ce.AllStreams()
	out := make(ConnectionsSummary, len(streams))

	for _, s := range streams {
		cPK := s.RawRemoteAddr().PK
		sPK := s.ServerPK()

		sPKs, ok := out[cPK]
		if ok && hasPK(sPKs, sPK) {
			continue
		}
		out[cPK] = append(sPKs, sPK)
	}

	return out
}

// serverSweepKey is the context key that opts a single dial into the
// all-servers sweep. Typed (not a bare string) so it cannot collide and so the
// only way to set it is WithServerSweep.
type serverSweepKey struct{}

// WithServerSweep opts the dials made with the returned context into a
// last-resort sweep: after the normal ladder fails, establish NEW sessions to
// every server in the deployment and try the destination through each.
//
// This is deliberately OPT-IN and must stay that way. The automatic fallback
// (dialViaConnectedServers) only reuses sessions this client already holds, so
// it costs a yamux stream per server and nothing more. A sweep costs a full
// Noise handshake per server. Firing that automatically on every failed
// resolution would turn one typo'd or dead public key into a handshake storm
// against the whole server fleet — and would defeat the dial-failure backoff
// (Client.dialFail), which exists precisely because repeated failed dials are
// expensive.
//
// It is for an operator dialing a key they know about out of band: a client
// that is in no discovery, was never seeded, and sits on a server this client
// holds no session to. That is the one case the normal ladder cannot reach.
func WithServerSweep(ctx context.Context) context.Context {
	return context.WithValue(ctx, serverSweepKey{}, true)
}

type dialFailBackoffOffKey struct{}

// WithoutDialFailBackoff makes DialStream try the ladder even inside the
// destination's failure-backoff window. It is for a caller that already paces
// its own redials to one peer it expects back soon, such as a visor redialing
// a hypervisor that just restarted.
func WithoutDialFailBackoff(ctx context.Context) context.Context {
	return context.WithValue(ctx, dialFailBackoffOffKey{}, true)
}

// dialFailFastCheck is dialFailCheck unless ctx opted out with
// WithoutDialFailBackoff.
func (ce *Client) dialFailFastCheck(ctx context.Context, dst Addr) (error, bool) {
	if off, _ := ctx.Value(dialFailBackoffOffKey{}).(bool); off {
		return nil, false
	}
	return ce.dialFailCheck(dst)
}

// serverSweepEnabled reports whether ctx opted into the sweep.
func serverSweepEnabled(ctx context.Context) bool {
	v, _ := ctx.Value(serverSweepKey{}).(bool)
	return v
}

// maxSweepNewSessions bounds the sweep's new-session handshakes. The deployment
// runs ~9 servers, so this is headroom rather than a real limit; it exists so a
// misconfigured discovery returning thousands of entries cannot hang the dial.
// The caller's context governs in practice.
const maxSweepNewSessions = 32

// sweepNewSessions is the opt-in last resort: enumerate every server in the
// discovery and try the destination through each one we are not already
// connected to.
//
// Servers we DO hold a session to are skipped: the caller has already tried
// them, either through the delegated/mesh phases or through
// dialViaConnectedServers, and retrying them here would only add latency to a
// dial that is already failing.
func (ce *Client) sweepNewSessions(ctx context.Context, addr Addr) (*Stream, error) {
	entries, err := ce.discoverServers(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("sweep: enumerate servers: %w", err)
	}

	tried := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if entry == nil || entry.Server == nil {
			continue
		}
		if _, ok := ce.session(entry.Static); ok {
			continue // already tried via an existing session
		}
		if tried >= maxSweepNewSessions {
			break
		}
		tried++

		dSes, err := ce.EnsureAndObtainSession(ctx, entry.Static)
		if err != nil {
			ce.log.WithError(err).WithField("server", entry.Static.Hex()).
				Debug("sweep: could not establish session")
			continue
		}
		stream, err := dSes.DialStream(ctx, addr)
		if err != nil {
			ce.log.WithError(err).WithField("server", entry.Static.Hex()).
				Debug("sweep: destination not reachable via this server")
			continue
		}
		ce.log.WithField("server", entry.Static.Hex()).WithField("remote_pk", addr.PK.Hex()).
			Debug("sweep: reached destination via a newly established session")
		ce.setCachedRoute(addr.PK, entry.Static)
		return stream, nil
	}
	return nil, fmt.Errorf("sweep: destination unreachable via %d newly dialed server(s): %w",
		tried, ErrCannotConnectToDelegated)
}

// EntryResolver answers "which servers bridge to this public key" without a
// discovery round-trip.
//
// This is the dependency-inversion seam that lets a resolver live OUTSIDE
// pkg/dmsg. A CXO-backed resolver is the motivating case: pkg/cxo imports
// pkg/dmsg/dmsg, so the dmsg client can never import CXO — but the visor
// imports both and can inject one. The discovery already publishes its whole
// clients-by-server mapping over CXO (FeedDMSGDClientsByServer), so a
// subscriber holds every entry locally and needs no per-dial lookup at all.
//
// A resolver MUST be fast and local. It is consulted on the dial path ahead of
// the discovery, and resolverTimeout bounds it precisely so that a resolver
// which is cold, syncing, or wedged degrades to a discovery lookup instead of
// stalling the dial. Answering "I don't know" quickly is always better than
// answering slowly.
//
// Whether to install one is a per-deployment judgment, not a default: the cost
// is a resident copy of the mapping (~930 client entries on the production
// deployment today, growing with the network) and the benefit scales with how
// many distinct peers this client dials. Right for a setup node, a route
// finder or a hypervisor; wrong for a microcontroller, a browser tab, or a
// short-lived CLI invocation that dials one known peer.
type EntryResolver interface {
	// Name identifies the resolver in logs and metrics.
	Name() string
	// Entry returns the peer's entry. Any error means "I cannot answer",
	// and resolution falls through to the next resolver.
	Entry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error)
}

// resolverTimeout bounds a single resolver call. Resolvers are meant to answer
// from memory, so this is a guard against a wedged implementation rather than a
// budget anything should need.
const resolverTimeout = 500 * time.Millisecond

// AddEntryResolver installs a resolver, consulted before the discovery in the
// order added.
//
// Call it during setup, before the client starts dialing: the resolver list is
// read without a lock on the dial path, which is safe for an append-only list
// that is fully built before serving and would not be safe for mutation
// afterwards.
func (ce *Client) AddEntryResolver(r EntryResolver) {
	if r == nil {
		return
	}
	ce.entryResolvers = append(ce.entryResolvers, r)
}

// resolveViaResolvers consults the installed resolvers in order, returning the
// first entry that actually carries client data. A resolver that errors, times
// out, or returns a server-only entry is skipped.
func (ce *Client) resolveViaResolvers(ctx context.Context, pk cipher.PubKey) (*disc.Entry, string, bool) {
	for _, r := range ce.entryResolvers {
		if ctx.Err() != nil {
			return nil, "", false
		}
		rctx, cancel := context.WithTimeout(ctx, resolverTimeout)
		entry, err := r.Entry(rctx, pk)
		cancel()
		if err != nil || entry == nil || entry.Client == nil {
			continue
		}
		return entry, r.Name(), true
	}
	return nil, "", false
}

// closeIfDialed closes ses only when this lookup is what opened it.
//
// EnsureAndObtainSession returns an EXISTING session on a cache hit, so closing
// its result unconditionally destroys a session the client is using for
// everything else. The loops below are especially prone to it: the first pass
// deliberately SKIPS a server that reported a non-public IP, so the second pass
// picks up the very session that pass is still relying on and closes it.
//
// Probing for this visor's own public IP must not cost it a session.
func (ce *Client) closeIfDialed(srvPK cipher.PubKey, ses ClientSession, hadBefore bool) {
	if hadBefore {
		return
	}
	if err := ses.Close(); err != nil {
		ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to close session")
	}
}

// DialStreamVia dials addr through a PINNED rendezvous server: it establishes a
// session to serverPK and dials the destination over that session. This is how
// a browser reaches a direct or hidden client by naming the server it sits on
// — <server-pk>.<dest-pk>.dmsg — when the destination's own entry names no
// server the dialer can use.
//
// A relay-attached client cannot do that, and should not have to. It holds one
// session, the relay, and an empty discovery by construction (see
// dmsgclient.StartDmsgLocalRelay), so EnsureAndObtainSession(serverPK) fails
// the entry lookup with error 100 whichever server is named — there is no
// address for it to dial. But a pin is not a demand for a particular session;
// it is the caller saying where the destination can be found. A relay answers
// that question better: DialStream tries relay sessions before any lookup, the
// relay resolves the destination with the visor's entry cache and forwards over
// the visor's own sessions, and since #4829 it can deliver over a terminal
// skynet leg straight to the destination visor. Falling through to the ordinary
// ladder honors the pin's intent rather than failing on its mechanism.
//
// With no relay the pin stays binding: the caller named a server deliberately
// and nothing here knows better.
func (ce *Client) DialStreamVia(ctx context.Context, serverPK cipher.PubKey, addr Addr) (*Stream, error) {
	ses, err := ce.EnsureAndObtainSession(ctx, serverPK)
	if err == nil {
		return ses.DialStream(ctx, addr)
	}
	if len(ce.sortedRelaySessions()) == 0 {
		return nil, fmt.Errorf("pin via dmsg server %s: %w", serverPK, err)
	}
	ce.log.WithError(err).WithField("server", serverPK).WithField("remote_pk", addr.PK).
		Debug("No session to the pinned server; dialing over the relay, which resolves the destination itself.")
	return ce.DialStream(ctx, addr)
}
