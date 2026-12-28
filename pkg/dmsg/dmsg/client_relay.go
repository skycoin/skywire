// Package dmsg pkg/dmsg/dmsg/client_relay.go c1-net-dmsg
//
// A dmsg client as a relay (#4484 stage 3): peers attach over skynet and it forwards their
// requests. It only copies ciphertext, and the destination sees the peer's key.
package dmsg

import (
	"context"
	"errors"
	"maps"
	"net"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
)

// DefaultClientMaxRelayedStreams is a visor's relay-slot cap, matching the server's. Bound
// it per visor with dmsg.relay_max_streams.
const DefaultClientMaxRelayedStreams = DefaultMaxRelayedStreams

// relayEntryLookupTimeout bounds the lookup that orders forward candidates. On a miss,
// latency order over all sessions is used.
const relayEntryLookupTimeout = 3 * time.Second

// ErrRelayPeerNotAllowed is returned by AcceptRelaySession when the allow
// callback refuses the handshaken peer.
var ErrRelayPeerNotAllowed = errors.New("dmsg: relay peer not allowed")

// SetSessionDialer sets or removes (nil) the dialer for non-native carriers. Safe before
// Serve and applies to later dials.
func (ce *Client) SetSessionDialer(d SessionDialer) {
	ce.convMx.Lock()
	ce.conf.SessionDialer = d
	ce.convMx.Unlock()
}

func (ce *Client) sessionDialer() SessionDialer {
	ce.convMx.RLock()
	defer ce.convMx.RUnlock()
	return ce.conf.SessionDialer
}

// AcceptRelaySession serves a remote peer's relay session until it ends, so run it in the
// accept goroutine. allow may reject, and conn is closed on every return.
func (ce *Client) AcceptRelaySession(ctx context.Context, conn net.Conn, allow func(cipher.PubKey) bool) error {
	return ce.acceptRelaySession(ctx, conn, allow, false)
}

// AcceptLocalRelaySession is for attaches this host made. Their streams are not charged to
// the relay budget, and socket mode and allowed_keys gate them.
func (ce *Client) AcceptLocalRelaySession(ctx context.Context, conn net.Conn, allow func(cipher.PubKey) bool) error {
	return ce.acceptRelaySession(ctx, conn, allow, true)
}

func (ce *Client) acceptRelaySession(ctx context.Context, conn net.Conn, allow func(cipher.PubKey) bool, local bool) error {
	ss, err := makeServerSession(metrics.NewEmpty(), &ce.EntityCommon, conn)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return err
	}
	pk := ss.RemotePK()
	log := ce.log.WithField("relay_peer", pk)
	if allow != nil && !allow(pk) {
		_ = conn.Close() //nolint:errcheck
		log.Debug("Refused relay session.")
		return ErrRelayPeerNotAllowed
	}
	ss.relayInbound = true
	ss.relayLocal = local
	conn = ss.GetConn() // holds data that came with the last handshake message

	ss.sm.mutx.Lock()
	ss.sm.yamux, err = yamux.Server(conn, YamuxConfig())
	if err != nil {
		ss.sm.mutx.Unlock()
		_ = conn.Close() //nolint:errcheck
		return err
	}
	ss.sm.addr = ss.sm.yamux.RemoteAddr()
	ss.sm.mutx.Unlock()

	ce.relaySessionsMx.Lock()
	if isClosed(ce.done) {
		ce.relaySessionsMx.Unlock()
		_ = ss.Close() //nolint:errcheck
		return errors.New("client closed")
	}
	old, hadOld := ce.relaySessions[pk]
	ce.relaySessions[pk] = ss.SessionCommon
	ce.relaySessionsMx.Unlock()
	if hadOld && old != ss.SessionCommon {
		_ = old.Close() //nolint:errcheck
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ss.Close() //nolint:errcheck
		case <-ce.done:
			_ = ss.Close() //nolint:errcheck
		case <-done:
		}
	}()

	log.Info("Started relay session.")
	ss.Serve()
	close(done)
	log.Info("Stopped relay session.")

	// Identity-checked: a fresh session for the same peer may already have
	// replaced this one.
	ce.relaySessionsMx.Lock()
	if ce.relaySessions[pk] == ss.SessionCommon {
		delete(ce.relaySessions, pk)
	}
	ce.relaySessionsMx.Unlock()
	return nil
}

// RelaySessions lists the peers currently attached to this client as a relay.
func (ce *Client) RelaySessions() []cipher.PubKey {
	ce.relaySessionsMx.Lock()
	defer ce.relaySessionsMx.Unlock()
	out := make([]cipher.PubKey, 0, len(ce.relaySessions))
	for pk := range ce.relaySessions {
		out = append(out, pk)
	}
	return out
}

// RelayedStreams reports how many relayed streams this client is carrying.
func (ce *Client) RelayedStreams() int {
	return int(ce.relayedStreams.Load())
}

// MaxRelayedStreams is the relay-slot cap (dmsg.relay_max_streams). Zero or less refuses to
// relay. Set once at construction.
func (ce *Client) MaxRelayedStreams() int {
	return ce.maxRelayedStreams
}

func (ce *Client) relaySession(pk cipher.PubKey) (*SessionCommon, bool) {
	ce.relaySessionsMx.Lock()
	defer ce.relaySessionsMx.Unlock()
	ses, ok := ce.relaySessions[pk]
	return ses, ok
}

func (ce *Client) closeRelaySessions() {
	ce.relaySessionsMx.Lock()
	sessions := ce.relaySessions
	ce.relaySessions = make(map[cipher.PubKey]*SessionCommon)
	ce.relaySessionsMx.Unlock()
	for _, ses := range sessions {
		_ = ses.Close() //nolint:errcheck
	}
}

// relayForwardSessions orders server sessions for dst, its delegated servers first, then by
// latency. Skynet attachments are skipped, so relays do not chain.
func (ce *Client) relayForwardSessions(dst cipher.PubKey) []*SessionCommon {
	// If dst itself is attached over skynet, deliver straight there. It must be added here
	// because sortedMeshSessions drops skynet sessions.
	if ses, ok := ce.session(dst); ok && ses.carrier == CarrierSkynet {
		return append([]*SessionCommon{ses}, ce.relayForwardMesh(dst)...)
	}
	return ce.relayForwardMesh(dst)
}

// relayForwardMesh is relayForwardSessions' ordinary path: server sessions
// only, ordered for dst.
func (ce *Client) relayForwardMesh(dst cipher.PubKey) []*SessionCommon {
	var delegated []cipher.PubKey
	ctx, cancel := context.WithTimeout(context.Background(), relayEntryLookupTimeout)
	defer cancel()
	if entry, err := ce.getClientEntryCached(ctx, dst); err == nil && entry != nil && entry.Client != nil {
		delegated = entry.Client.DelegatedServers
	}
	ordered := append(ce.sortedDelegatedSessions(delegated), ce.sortedMeshSessions(delegated)...)
	out := make([]*SessionCommon, 0, len(ordered))
	// Try the server that last reached dst first, since deployment services have no entry and
	// each wrong server costs a handshake timeout.
	if cached, ok := ce.getCachedRoute(dst); ok && !ce.relayForwardFailed(dst, cached) {
		if ses, ok := ce.session(cached); ok && ses.carrier != CarrierSkynet {
			out = append(out, ses)
		}
	}
	// Peers that recently failed for dst go last: during the #4703 rollout a
	// server without it lets a relayed request hit the handshake timeout.
	var failed []*SessionCommon
	for _, s := range ordered {
		if s.carrier == CarrierSkynet || (len(out) > 0 && s.SessionCommon == out[0]) {
			continue
		}
		if ce.relayForwardFailed(dst, s.RemotePK()) {
			failed = append(failed, s.SessionCommon)
			continue
		}
		out = append(out, s.SessionCommon)
	}
	return append(out, failed...)
}

// relayFailureBackoff is how long a refusing or failing relay is left alone. A failed dial
// serves as capability negotiation.
const relayFailureBackoff = 5 * time.Minute

// relayProbation is how long a relay session must last to count as a disconnect. Refusal can
// only come after the Noise handshake, by closing.
const relayProbation = 10 * time.Second

// errRelayNominated is the sentinel the serve loop is woken with when new
// relay candidates arrive while it is parked waiting for a session to fail.
var errRelayNominated = errors.New("dmsg: relay candidates changed")

// SetRelayPeers replaces the relay nominees at port. The serve loop dials them first and
// dials prefer them. An empty set withdraws. It reports a change.
func (ce *Client) SetRelayPeers(pks []cipher.PubKey, port uint16) bool {
	ce.relayMx.Lock()
	changed := len(pks) != len(ce.relayPeers) || port != ce.relayPort
	next := make(map[cipher.PubKey]struct{}, len(pks))
	for _, pk := range pks {
		if pk.Null() || pk == ce.pk {
			continue
		}
		next[pk] = struct{}{}
		if _, had := ce.relayPeers[pk]; !had {
			changed = true
		}
	}
	ce.relayPeers = next
	ce.relayPort = port
	if changed {
		ce.relayGen++
	}
	ce.relayMx.Unlock()
	// Wake the loop for an unchanged set while a nominee is pending, since nothing else reruns
	// the pass when its backoff expires.
	if !changed && !ce.relayPending() {
		return false
	}
	if !changed {
		ce.relayMx.Lock()
		ce.relayGen++
		ce.relayMx.Unlock()
	}
	// Wake a serve loop parked on errCh so it re-evaluates the candidate list.
	ce.sesMx.Lock()
	if !isClosed(ce.done) {
		select {
		case ce.errCh <- errRelayNominated:
		default:
		}
	}
	ce.sesMx.Unlock()
	return changed
}

// relayPending reports whether a nominee is dialable right now (not backed
// off) while no relay session exists.
func (ce *Client) relayPending() bool {
	return len(ce.relayEntries()) > 0 && !ce.hasRelaySession()
}

// relayGeneration is the nomination change counter (see SetRelayPeers).
func (ce *Client) relayGeneration() uint64 {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	return ce.relayGen
}

// RelayPeers returns the current relay nominees.
func (ce *Client) RelayPeers() []cipher.PubKey {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	out := make([]cipher.PubKey, 0, len(ce.relayPeers))
	for pk := range ce.relayPeers {
		out = append(out, pk)
	}
	return out
}

// relayEntries returns server entries for the nominated relays this client has
// no session with and is not backing off, at their skynet address.
func (ce *Client) relayEntries() []*disc.Entry {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	if len(ce.relayPeers) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]*disc.Entry, 0, len(ce.relayPeers))
	for pk := range ce.relayPeers {
		if _, ok := ce.session(pk); ok {
			continue
		}
		if until, ok := ce.relayFailAt[pk]; ok && now.Before(until) {
			continue
		}
		out = append(out, &disc.Entry{
			Static: pk,
			Server: &disc.Server{Address: SkynetAddr(pk, ce.relayPort), AvailableSessions: 1},
		})
	}
	return out
}

// isRelayPeer reports whether pk is a current relay nominee.
func (ce *Client) isRelayPeer(pk cipher.PubKey) bool {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	_, ok := ce.relayPeers[pk]
	return ok
}

// relayTimeoutRetry is the backoff after a timeout, which at boot says nothing about the
// nominee. Refusals get relayFailureBackoff.
const relayTimeoutRetry = 30 * time.Second

// relayBackoffFor picks a failed nominee's backoff. Nothing listening, as during a visor
// restart, retries as soon as a timeout does.
func relayBackoffFor(err error) time.Duration {
	var nerr net.Error
	var opErr *net.OpError
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &nerr) && nerr.Timeout()) ||
		(errors.As(err, &opErr) && opErr.Op == "dial") {
		return relayTimeoutRetry
	}
	return relayFailureBackoff
}

// noteRelayFailure backs a nominee off for d after a failed session dial.
func (ce *Client) noteRelayFailure(pk cipher.PubKey, d time.Duration) {
	ce.relayMx.Lock()
	if ce.relayFailAt == nil {
		ce.relayFailAt = make(map[cipher.PubKey]time.Time)
	}
	ce.relayFailAt[pk] = time.Now().Add(d)
	ce.relayMx.Unlock()
}

// hasRelaySession reports whether any current session rides the skynet carrier.
func (ce *Client) hasRelaySession() bool {
	ce.sessionsMx.Lock()
	defer ce.sessionsMx.Unlock()
	for _, ses := range ce.sessions {
		if ses.carrier == CarrierSkynet {
			return true
		}
	}
	return false
}

// sessionsSatisfied means MinSessions servers plus a relay when nominees are dialable. A
// relay is no substitute, since the entry names servers only. For MinSessions != 0.
func (ce *Client) sessionsSatisfied() bool {
	if ce.relayOnly && ce.hasRelaySession() {
		// A relay-only client on a relay needs nothing else (#4484 stage 4).
		return true
	}
	if ce.serverSessionCount() < ce.MinSessions() {
		return false
	}
	if len(ce.relayEntries()) > 0 && !ce.hasRelaySession() {
		return false
	}
	return true
}

// sortedRelaySessions returns skynet sessions by latency. DialStream tries them before any
// server session.
func (ce *Client) sortedRelaySessions() []ClientSession {
	var out []ClientSession
	for _, ses := range ce.allClientSessions(ce.porter) {
		if ses.carrier == CarrierSkynet {
			out = append(out, ses)
		}
	}
	sortSessionsByLatency(out)
	return out
}

// relayBackedOff reports whether nominee pk is inside its failure backoff.
func (ce *Client) relayBackedOff(pk cipher.PubKey) bool {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	until, ok := ce.relayFailAt[pk]
	return ok && time.Now().Before(until)
}

// relayForwardFailureTTL is how long a (destination, peer) pair that failed a
// relayed forward is demoted to the end of the relay's forwarding order.
const relayForwardFailureTTL = 2 * time.Minute

// relayDialSkipTTL is how long the relay is skipped for a destination it just failed, so
// server phases are not delayed.
const relayDialSkipTTL = time.Minute

type dstPeer struct{ dst, peer cipher.PubKey }

// noteRelayForwardFailure records that peer could not carry a relayed request
// to dst (relay side), and evicts a cached route that pointed at it.
func (ce *Client) noteRelayForwardFailure(dst, peer cipher.PubKey) {
	ce.relayMx.Lock()
	if ce.relayForwardBad == nil {
		ce.relayForwardBad = make(map[dstPeer]time.Time)
	}
	if len(ce.relayForwardBad) >= failureRecordsMax {
		maps.DeleteFunc(ce.relayForwardBad, func(_ dstPeer, until time.Time) bool { return time.Now().After(until) })
	}
	ce.relayForwardBad[dstPeer{dst, peer}] = time.Now().Add(relayForwardFailureTTL)
	ce.relayMx.Unlock()
	if cached, ok := ce.getCachedRoute(dst); ok && cached == peer {
		ce.evictCachedRoute(dst)
	}
}

// relayForwardFailed reports whether peer recently failed to carry a relayed
// request to dst.
func (ce *Client) relayForwardFailed(dst, peer cipher.PubKey) bool {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	until, ok := ce.relayForwardBad[dstPeer{dst, peer}]
	return ok && time.Now().Before(until)
}

// noteRelayDialFailure records (dialer side) that the relay could not reach dst.
func (ce *Client) noteRelayDialFailure(dst cipher.PubKey) {
	ce.relayMx.Lock()
	if ce.relayDialSkip == nil {
		ce.relayDialSkip = make(map[cipher.PubKey]time.Time)
	}
	ce.relayDialSkip[dst] = time.Now().Add(relayDialSkipTTL)
	ce.relayMx.Unlock()
}

// relayDialSkipped reports whether dials to dst currently bypass the relay.
func (ce *Client) relayDialSkipped(dst cipher.PubKey) bool {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	until, ok := ce.relayDialSkip[dst]
	return ok && time.Now().Before(until)
}

// RelayBackoffs lists the relay nominees currently backed off after a failed
// attach, with the time each backoff lapses. For `visor state`.
func (ce *Client) RelayBackoffs() map[cipher.PubKey]time.Time {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	out := make(map[cipher.PubKey]time.Time, len(ce.relayFailAt))
	now := time.Now()
	for pk, until := range ce.relayFailAt {
		if until.After(now) {
			out[pk] = until
		}
	}
	return out
}

// RelayDialSkips lists the destinations DialStream is currently not trying
// over the relay (the relay failed to reach them), with the skip's end.
func (ce *Client) RelayDialSkips() map[cipher.PubKey]time.Time {
	ce.relayMx.Lock()
	defer ce.relayMx.Unlock()
	out := make(map[cipher.PubKey]time.Time, len(ce.relayDialSkip))
	now := time.Now()
	for pk, until := range ce.relayDialSkip {
		if until.After(now) {
			out[pk] = until
		}
	}
	return out
}

// RelaySessionStreams is the open-stream count of every peer attached to
// this client as a relay (the "Relaying for" side).
func (ce *Client) RelaySessionStreams() map[cipher.PubKey]int {
	ce.relaySessionsMx.Lock()
	defer ce.relaySessionsMx.Unlock()
	out := make(map[cipher.PubKey]int, len(ce.relaySessions))
	for pk, ses := range ce.relaySessions {
		out[pk] = ses.NumStreams()
	}
	return out
}

// hasServerSession reports whether any session is to a dmsg server (not the
// skynet relay carrier): what a discovery entry can name.
func (ce *Client) hasServerSession() bool { return ce.serverSessionCount() > 0 }

// serverSessionCount counts the sessions to dmsg servers, without relays.
func (ce *Client) serverSessionCount() int {
	ce.sessionsMx.Lock()
	defer ce.sessionsMx.Unlock()
	n := 0
	for _, ses := range ce.sessions {
		if ses.carrier != CarrierSkynet {
			n++
		}
	}
	return n
}

// RelayRefused counts requests refused with ErrRelayCapacityReached, shown in `visor state`
// to diagnose a full hub.
func (ce *Client) RelayRefused() int {
	return int(ce.relayRefused.Load())
}
