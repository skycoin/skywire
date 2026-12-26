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
	// Fail fast inside a destination's backoff window (Client.dialFail), since the full dial
	// ladder is costly to repeat.
	if failErr, backing := ce.dialFailFastCheck(ctx, addr); backing {
		return nil, failErr
	}

	// lastCause keeps a specific per-attempt failure, so ErrCannotConnectToDelegated says why
	// and not only that everything failed.
	var lastCause error

	// Try relays first, before discovery, cached route and server sessions, since a relay
	// resolves and forwards itself.
	if relaySessions := ce.sortedRelaySessions(); len(relaySessions) > 0 && !ce.relayDialSkipped(addr.PK) {
		stream, ok, cause := ce.sequentialPhaseDial(ctx, addr, relaySessions, len(relaySessions))
		noteDialCause(&lastCause, cause)
		if ok {
			ce.dialFailClear(addr)
			return stream, nil
		}
		// Skip the relay for this destination for a while, since its servers may predate #4703.
		ce.noteRelayDialFailure(addr.PK)
	}

	entry, discErr := ce.getClientEntryCached(ctx, addr.PK)
	if discErr != nil {
		// Lookup failed, so try all connected servers as forwarders, if enough context time remains
		// to avoid races.
		if ctx.Err() == nil && ce.hasEnoughTimeForFallback(ctx) {
			// Log the destination PK, since deployment services always fail lookup and must be told
			// apart from real unreachable peers.
			ce.log.WithError(discErr).WithField("remote_pk", addr.PK.Hex()).
				Debug("Discovery lookup failed, trying connected servers")
			// Budget for all connected sessions at HandshakeTimeout each, since the destination may sit
			// on any server, not only the first.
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

	// Phases 1 and 2 use existing sessions. A failed dial frees its port (#2301), so the cap is
	// generous, as stale entries need more than 2 tries.
	const maxPerExistingPhase = 16
	// Phase 3 opens new sessions with a full handshake each, so its cap is tighter.
	const maxPerNewPhase = 2

	// Phase 1 tries delegated sessions one at a time, bounded by HandshakeTimeout, since
	// parallel or shorter contexts orphan streams (see sequentialPhaseDial).
	delegatedSessions := ce.sortedDelegatedSessions(entry.Client.DelegatedServers)
	stream, ok, cause := ce.sequentialPhaseDial(ctx, addr, delegatedSessions, maxPerExistingPhase)
	noteDialCause(&lastCause, cause)
	if ok {
		ce.dialFailClear(addr)
		return stream, nil
	}

	// Phase 2 tries other existing sessions by latency, relying on the server mesh and skipping
	// negative-cached pairs.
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

	// Do not record failure if the caller's context ran out, else its short deadline fast-fails
	// other callers.
	if ctx.Err() == nil {
		ce.dialFailRecord(addr, dialLadderErr(lastCause))
	}
	return nil, dialLadderErr(lastCause)
}

// noteDialCause keeps the first failure, since the earliest phase had the likeliest sessions.
func noteDialCause(dst *error, cause error) {
	if dst == nil || cause == nil || *dst != nil {
		return
	}
	*dst = cause
}

// dialLadderErr returns the 202 error carrying the cause. errors.Is still matches, since it
// compares codes.
func dialLadderErr(cause error) error {
	if cause == nil {
		return ErrCannotConnectToDelegated
	}
	return ErrCannotConnectToDelegated.Wrap(cause)
}

// getClientEntryCached tries the cache, DHT, then HTTP. A cached server entry is a miss,
// else DialStream dereferences a nil Client and panics.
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

// sequentialPhaseDial dials sessions in order with the parent ctx. A shorter or parallel
// context leaves orphan streams in the destination's accept queue.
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

// sortSessionsByLatency sorts by last ping latency, unmeasured last. Sessions at
// pingDeadThreshold failures sort behind all, as their old latency is misleading.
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

// dialViaConnectedServers forwards via all server sessions, the destination's own first,
// for PKs not in discovery.
func (ce *Client) dialViaConnectedServers(ctx context.Context, addr Addr) (*Stream, error) {
	sessions := ce.allClientSessions(ce.porter)
	sortSessionsByLatency(sessions)

	// Try the destination's own session first, since that server can forward to its direct
	// client at once.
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

// LookupIPGeo gets public IP and geolocation from a server. Older servers return an empty
// GeoCountry, so fall back to local geoip.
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

	// Try each delegated server, closing the session after getting the IP.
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

// LookupIPsByFamily returns one public IPv4 and IPv6, from LookupIP on each session, whose
// family decides which. nil means none was learned.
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

// ConnectedServersPK returns connected server PKs. Relay sessions are listed by
// ConnectedRelaysPK.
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

// serverSweepKey is the context key for the all-servers sweep, set only by WithServerSweep.
type serverSweepKey struct{}

// WithServerSweep adds a last-resort dial through every server. Keep it opt-in, since each
// needs a full Noise handshake and a bad PK would storm them.
func WithServerSweep(ctx context.Context) context.Context {
	return context.WithValue(ctx, serverSweepKey{}, true)
}

type dialFailBackoffOffKey struct{}

// WithoutDialFailBackoff ignores the failure backoff, for callers that pace their own
// redials, such as to a restarted hypervisor.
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

// maxSweepNewSessions bounds sweep handshakes so a huge discovery list cannot hang the dial.
const maxSweepNewSessions = 32

// sweepNewSessions tries the destination through each server we have no session with, as the
// others were already tried.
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

// EntryResolver finds a key's servers locally, letting CXO resolvers inject from outside
// pkg/dmsg. It must be fast, as it runs on the dial path.
type EntryResolver interface {
	// Name identifies the resolver in logs and metrics.
	Name() string
	// Entry returns the peer's entry. Any error means "I cannot answer",
	// and resolution falls through to the next resolver.
	Entry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error)
}

// resolverTimeout bounds one resolver call, to guard against a wedged one.
const resolverTimeout = 500 * time.Millisecond

// AddEntryResolver adds a resolver. Call it before dialing starts, since the list is read
// without a lock.
func (ce *Client) AddEntryResolver(r EntryResolver) {
	if r == nil {
		return
	}
	ce.entryResolvers = append(ce.entryResolvers, r)
}

// resolveViaResolvers returns the first entry with client data, skipping resolvers that
// fail, time out or return server-only entries.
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

// closeIfDialed closes ses only if this lookup opened it, since a cache hit returns a
// session the client still uses.
func (ce *Client) closeIfDialed(srvPK cipher.PubKey, ses ClientSession, hadBefore bool) {
	if hadBefore {
		return
	}
	if err := ses.Close(); err != nil {
		ce.log.WithError(err).WithField("server_pk", srvPK).Warn("Failed to close session")
	}
}

// DialStreamVia dials addr through serverPK. A relay-attached client cannot dial it and
// uses the normal DialStream ladder instead (#4829).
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
