// Package dmsg pkg/dmsg/dmsg/client_sessions.go c1-net-dmsg
package dmsg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/0magnet/yamux"
	"github.com/xtaci/smux"
	"golang.org/x/net/proxy"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// EnsureAndObtainSession attempts to obtain a session.
// If the session does not exist, we will attempt to establish one.
// It returns an error if the session does not exist AND cannot be established.
//
// sesMx is released across the discovery lookup (getServerEntry) because
// ce.dc may be a dmsgfirst-wrapped client whose primary path dials over
// DMSG itself — DialStream → phase 3 → EnsureAndObtainSession on the
// same goroutine, which would re-acquire sesMx and self-deadlock on a
// non-reentrant mutex. It is released across the dial too, for the same
// reason; what serializes concurrent dials to one server is not sesMx but
// dialSessionOnce, which is where the reason they must be serialized is
// written down.
//
// We also resolve the server entry from the local entryCache first when
// possible. If we go to ce.dc here, the dmsgfirst wrapper's primary
// path is dmsghttp — which is itself a DialStream that lands back in
// EnsureAndObtainSession to set up its session, calls getServerEntry,
// and recurses into the same disc.Entry call until the goroutine stack
// blows up. The cache short-circuit removes that loop entirely for any
// server PK we already know about (configured servers are pre-seeded by
// dmsgc.New, so the common case never makes a network lookup; runtime-
// learned servers fall through to the slower disc-client path which
// only recurses if we genuinely don't have the entry yet — and even
// then, the recursion bottoms out as soon as one configured server's
// session is dialed and seeds itself).
func (ce *Client) EnsureAndObtainSession(ctx context.Context, srvPK cipher.PubKey) (ClientSession, error) {
	ce.sesMx.Lock()
	if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
		ce.sesMx.Unlock()
		return dSes, nil
	}
	ce.sesMx.Unlock()

	srvEntry, err := ce.resolveServerEntry(ctx, srvPK)
	if err != nil {
		return ClientSession{}, err
	}

	ce.sesMx.Lock()
	// Re-check after re-locking — another goroutine may have raced
	// us to establish a session for the same server PK while we
	// were doing the discovery lookup. Use it instead of dialing
	// a duplicate.
	if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
		ce.sesMx.Unlock()
		return dSes, nil
	}
	ce.sesMx.Unlock()
	// Dial WITHOUT holding sesMx. With single-client self-hosted discovery
	// (the client's own dmsg-HTTP transport carries discovery lookups),
	// dialSession's session-serve / entry-registration path can re-enter
	// EnsureAndObtainSession through this same client. Holding sesMx here
	// would re-lock this non-reentrant mutex on the same goroutine and
	// deadlock the whole dmsg client — a fatal, fleet-wide wedge.
	// dialSessionOnce coalesces racing callers so the dial happens once.
	return ce.dialSessionOnce(ctx, srvEntry)
}

// sessionDialFlight is one in-flight session dial to a server, shared by every
// caller that asked for that server while it was running.
type sessionDialFlight struct {
	done chan struct{}
	ses  ClientSession
	err  error
}

// sessionDialFlightWait bounds how long a caller waits on someone else's dial
// before dialing itself. A dial is bounded by DialTimeout plus the handshake,
// so reaching this means the leader is stuck somewhere unforeseen; dialing
// anyway is exactly today's behavior, which is a far better degradation than
// blocking a caller forever.
var sessionDialFlightWait = DialTimeout + 2*HandshakeTimeout

// dialSessionOnce establishes a session to entry.Static, coalescing concurrent
// callers so that exactly one dial per server is ever in flight.
//
// A duplicate dial is not merely wasted work, it is DESTRUCTIVE at both ends. A
// dmsg server keeps one session per client PK, so the second session evicts the
// first at the server (setSession, newest-session-wins) and the first dies with
// a remote close; the client's own finishDialedSession then does the same to its
// map, closing the predecessor it just handed to another caller. Both ends of a
// live session — and every stream on it — are lost, and the Serve loop re-dials
// the server it never lost.
//
// Nothing serialized these before: EnsureAndObtainSession re-checks the session
// map and then dials WITHOUT holding sesMx (it must not hold it: the dial path
// can re-enter session establishment through a self-hosted discovery and would
// self-deadlock on a non-reentrant mutex), so N callers arriving together for a
// server with no session all miss the check and all dial. The pinned-rendezvous
// hostname in pkg/dmsgweb — <server-pk>.<dest-pk>.dmsg — is the way a user
// reaches that: a browser opens several connections for one page and each one
// dials the named server.
//
// The flight covers only the dial, never the discovery lookup that precedes it,
// so the re-entrancy the sesMx comment warns about cannot land inside it:
// dialSession does no lookups, and the entry-registration callback that can
// re-enter runs AFTER the session is in the map, where the cache check
// short-circuits. The bounded wait below is there in case that reasoning is
// ever wrong: a caller degrades to today's duplicate dial rather than wedging.
func (ce *Client) dialSessionOnce(ctx context.Context, entry *disc.Entry) (ClientSession, error) {
	srvPK := entry.Static

	ce.dialFlightMx.Lock()
	if fl, ok := ce.dialFlight[srvPK]; ok {
		ce.dialFlightMx.Unlock()
		select {
		case <-fl.done:
			// The map is the truth: the leader's session may already have been
			// replaced by a later reconnect while we waited.
			if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
				return dSes, nil
			}
			return fl.ses, fl.err
		case <-ctx.Done():
			return ClientSession{}, ctx.Err()
		case <-time.After(sessionDialFlightWait):
			// Fall through and dial: see sessionDialFlightWait.
			return ce.dialSession(ctx, entry)
		}
	}
	fl := &sessionDialFlight{done: make(chan struct{})}
	if ce.dialFlight == nil {
		ce.dialFlight = make(map[cipher.PubKey]*sessionDialFlight)
	}
	ce.dialFlight[srvPK] = fl
	ce.dialFlightMx.Unlock()

	fl.ses, fl.err = ce.dialSession(ctx, entry)

	// Publish the result BEFORE dropping the flight, so a caller that grabs
	// this flight in the instant between the two takes the finished result
	// instead of becoming a second leader and dialing a duplicate.
	close(fl.done)
	ce.dialFlightMx.Lock()
	if ce.dialFlight[srvPK] == fl {
		delete(ce.dialFlight, srvPK)
	}
	ce.dialFlightMx.Unlock()

	return fl.ses, fl.err
}

// EnsureSession ensures the existence of a session.
// It returns an error if the session does not exist AND cannot be established.
func (ce *Client) EnsureSession(ctx context.Context, entry *disc.Entry) error {
	ce.sesMx.Lock()
	// If session with server of pk already exists, skip.
	if _, ok := ce.clientSession(ce.porter, entry.Static); ok {
		ce.sesMx.Unlock()
		ce.log.WithField("remote_pk", entry.Static).Debug("Session already exists...")
		return nil
	}
	ce.sesMx.Unlock()
	// Work on a shallow copy: callers can share one configured *disc.Entry
	// across concurrent EnsureSession calls (dmsg-disc's connectConfiguredServers
	// + updateServers both iterate the same preloaded server slice), so
	// mutating entry.Protocol in place is a data race against those readers.
	// The shallow copy shares the read-only Server pointer, which is fine.
	e := *entry
	// Override the entry's Protocol only when this client explicitly configures
	// one. Unconditionally assigning conf.Protocol (usually "") erased the
	// server's advertised "quic", so every EnsureSession-path dial silently
	// downgraded to TCP — pickCarrier never saw the QUIC endpoint.
	if ce.conf.Protocol != "" {
		e.Protocol = ce.conf.Protocol
	}
	// Dial WITHOUT holding sesMx — same re-entrancy hazard as
	// EnsureAndObtainSession: the dial path can re-enter session
	// establishment via the self-hosted transport, which would
	// self-deadlock on the non-reentrant sesMx. Coalesced, so the Serve
	// loop's dial and a caller's dial to the same server are one dial and
	// not two sessions that evict each other.
	_, err := ce.dialSessionOnce(ctx, &e)
	return err
}

// It is expected that the session is created and served before the context cancels, otherwise an error will be returned.
// NOTE: This should not be called directly as it may lead to session duplicates.
// Only `ensureSession` or `EnsureAndObtainSession` should call this function.
// pickCarrier chooses the dmsg carrier (network + dial address) for a server
// entry from an ordered carrier preference. The first listed carrier the server
// advertises wins. Empty list or no match falls back to the default: QUIC when
// the server advertises a QUIC endpoint (Protocol "quic" + AddressUDP), else the
// legacy TCP path. Unknown carrier names are skipped. Pure — unit-tested.
// hasCarrier reports whether c is in the client's ordered carrier preference.
// rankOfCarrier returns the index of c in the ordered preference (lower =
// more preferred), or -1 if c is not listed.
func rankOfCarrier(carriers []string, c string) int {
	for i, x := range carriers {
		if x == c {
			return i
		}
	}
	return -1
}

// canDialTCP reports whether this client may dial a server's TCP endpoint: an
// explicit carrier list must name tcp, and an EMPTY list is the native default,
// which has always meant "QUIC when advertised, else TCP". The fallback
// branches below used hasCarrier alone, and hasCarrier(nil, tcp) is false, so a
// client on the default could never fall back from a failed QUIC or WT dial —
// it just failed the server and moved on.
func (ce *Client) canDialTCP() bool {
	return len(ce.conf.Carriers) == 0 || hasCarrier(ce.conf.Carriers, CarrierTCP)
}

func hasCarrier(carriers []string, c string) bool {
	return slices.Contains(carriers, c)
}

// prefersWTOverWS reports whether the carrier preference lists WebTransport
// ahead of WebSocket — the browser-bootstrap case where a wss session should
// be dropped once a WT session exists. Native clients (no WT, or WS-less) → false.
func prefersWTOverWS(carriers []string) bool {
	wt, ws := -1, -1
	for i, c := range carriers {
		switch c {
		case CarrierWT:
			if wt < 0 {
				wt = i
			}
		case CarrierWS:
			if ws < 0 {
				ws = i
			}
		}
	}
	return wt >= 0 && ws >= 0 && wt < ws
}

// Timeouts and backoff for carrier convergence.
const (
	carrierConvergeResolveTimeout = 10 * time.Second
	carrierConvergeDialTimeout    = 8 * time.Second
	// carrierConvergeBackoff is how long to leave a session on its current
	// carrier after a converge re-dial landed on a less-preferred one (or
	// failed) — long enough that an unreachable preferred endpoint doesn't
	// churn, short enough that a transiently-down one recovers.
	carrierConvergeBackoff = 5 * time.Minute
)

// SessionCarrier summarizes one live dmsg-server session's carrier, for the
// convergence CLI/RPC. Preferred is the most-preferred carrier the server
// currently advertises per the client's ordered Carriers preference (empty if
// no preference is set or none is advertised).
type SessionCarrier struct {
	ServerPK  cipher.PubKey `json:"server_pk"`
	Carrier   string        `json:"carrier"`
	Addr      string        `json:"addr"`
	Preferred string        `json:"preferred,omitempty"`
	Note      string        `json:"note,omitempty"` // why the last converge attempt didn't reach Preferred
}

// SetCarriers overrides the client's ordered carrier preference at runtime
// (nil restores Config.Carriers). See ConvergeCarriers.
func (ce *Client) SetCarriers(carriers []string) {
	ce.convMx.Lock()
	if carriers == nil {
		ce.carriersOverride = nil
	} else {
		ce.carriersOverride = append([]string(nil), carriers...)
	}
	ce.convMx.Unlock()
}

// Carriers returns the client's effective ordered carrier preference (the
// runtime override if set, else Config.Carriers).
func (ce *Client) Carriers() []string {
	return append([]string(nil), ce.effectiveCarriers()...)
}

// effectiveCarriers is the runtime override if set, else Config.Carriers.
func (ce *Client) effectiveCarriers() []string {
	ce.convMx.RLock()
	defer ce.convMx.RUnlock()
	if ce.carriersOverride != nil {
		return ce.carriersOverride
	}
	return ce.conf.Carriers
}

// SetLiveDiscovery installs a live-only discovery client used by carrier
// convergence to read a server's CURRENT WT/QUIC endpoints. The client's
// default disc (ce.dc) is a static-seed-first fallback that shadows those
// rotating fields, so convergence would otherwise never see them.
func (ce *Client) SetLiveDiscovery(dc disc.APIClient) {
	ce.convMx.Lock()
	ce.liveDisc = dc
	ce.convMx.Unlock()
}

// liveServerEntry resolves a server's CURRENT entry, preferring the live-only
// discovery client (SetLiveDiscovery) over the default static-seed-first dc.
func (ce *Client) liveServerEntry(ctx context.Context, pk cipher.PubKey) (*disc.Entry, error) {
	ce.convMx.RLock()
	live := ce.liveDisc
	ce.convMx.RUnlock()
	if live != nil {
		return getServerEntry(ctx, live, pk)
	}
	return getServerEntry(ctx, ce.dc, pk)
}

// SessionCarriers returns the carrier each live server session is using, plus
// the most-preferred carrier that server currently advertises. Read-only.
func (ce *Client) SessionCarriers() []SessionCarrier {
	carriers := ce.effectiveCarriers()
	ce.sessionsMx.Lock()
	out := make([]SessionCarrier, 0, len(ce.sessions))
	for pk, s := range ce.sessions {
		out = append(out, SessionCarrier{ServerPK: pk, Carrier: s.carrier, Addr: s.carrierAddr})
	}
	ce.sessionsMx.Unlock()
	if len(carriers) == 0 {
		return out
	}
	for i := range out {
		ctx, cancel := context.WithTimeout(context.Background(), carrierConvergeResolveTimeout)
		entry, err := ce.liveServerEntry(ctx, out[i].ServerPK)
		cancel()
		if err == nil && entry != nil && entry.Server != nil {
			if want, _ := pickCarrier(carriers, entry); want != "" {
				out[i].Preferred = want
			}
		}
		if out[i].Preferred != "" && out[i].Preferred != out[i].Carrier {
			out[i].Note = ce.carrierNote(out[i].ServerPK)
		}
	}
	return out
}

// ConvergeCarriers re-dials each live server session that isn't already on the
// most-preferred carrier that server advertises (per the client's ordered
// Carriers preference), converging it. dialSession is newest-session-wins, so a
// successful re-dial atomically REPLACES the session (the session count never
// grows). A re-dial that lands on a LESS-preferred carrier (e.g. an unreachable
// WT/QUIC endpoint that falls back to ws/tcp) backs the server off so it doesn't
// thrash on a timer.
//
// It resolves each server through the live-only discovery client (see
// SetLiveDiscovery) so it sees the server's current AddressWT/CertHashWT/
// AddressUDP, which the default static-seed-first disc client shadows.
//
// No-op when no carrier preference is set (empty Carriers = native default,
// already optimal). Safe to call on a timer or on demand. Returns the number of
// sessions re-dialed onto a MORE-preferred carrier this call.
// (probeCarrierErr is gone: converge now dials the wanted carrier directly
// via dialSessionOn, so the dial error itself carries the failure reason.)

func (ce *Client) ConvergeCarriers() int {
	carriers := ce.effectiveCarriers()
	if len(carriers) == 0 {
		return 0
	}
	type snap struct {
		pk      cipher.PubKey
		carrier string
		streams int
	}
	ce.sessionsMx.Lock()
	sessions := make([]snap, 0, len(ce.sessions))
	for pk, s := range ce.sessions {
		sessions = append(sessions, snap{pk, s.carrier, s.NumStreams()})
	}
	ce.sessionsMx.Unlock()

	converged := 0
	for _, s := range sessions {
		if s.carrier == CarrierSkynet {
			continue // a relay has one carrier and no discovery entry to converge on
		}
		if s.streams != 0 {
			// Replacing the session would close its open streams, such as a
			// setup node RPC in the middle of a route setup. Try again later.
			continue
		}
		if ce.carrierBackedOff(s.pk) {
			continue
		}
		rctx, rcancel := context.WithTimeout(context.Background(), carrierConvergeResolveTimeout)
		entry, err := ce.liveServerEntry(rctx, s.pk)
		rcancel()
		if err != nil || entry == nil || entry.Server == nil {
			ce.log.WithError(err).WithField("remote_pk", s.pk).Debug("carrier converge: live discovery lookup failed")
			continue
		}
		want, _ := pickCarrier(carriers, entry)
		if want == "" || want == s.carrier {
			continue // no advertised preferred carrier, or already on it
		}
		// Converge UP the preference only. Both the target and the current
		// carrier must be listed, and the target must rank strictly higher
		// (lower index). If the current carrier isn't in the preference at all,
		// leave it — the operator's preference doesn't cover it, so we must
		// never downgrade (e.g. carriers=[wt,ws] must not move a quic session
		// to ws).
		wantRank := rankOfCarrier(carriers, want)
		curRank := rankOfCarrier(carriers, s.carrier)
		if wantRank < 0 || curRank < 0 || wantRank >= curRank {
			continue
		}
		// Dial the WANTED carrier only (dialSessionOn — no fallback). Using
		// the fallback-capable dialSession here was a session-churn machine:
		// newest-session-wins registers the dial result BEFORE this code can
		// judge it, so a WT attempt that fell back to wss REPLACED (and
		// closed) the healthy wss session with its own twin — every converge
		// tick, for every server whose preferred carrier was unreachable.
		// Live symptom: constant "Session stopped … session shutdown" +
		// re-dials, session counts ballooning past sessions_count, and
		// transports starving as their signaling sessions flapped.
		dctx, dcancel := context.WithTimeout(context.Background(), carrierConvergeDialTimeout)
		_, derr := ce.dialSessionOn(dctx, entry, want)
		dcancel()
		if derr != nil {
			ce.log.WithError(derr).WithField("remote_pk", s.pk).Debug("carrier converge: preferred-carrier dial failed; backing off")
			ce.noteCarrierFailure(s.pk, fmt.Sprintf("%s dial failed: %v", want, derr))
			continue
		}
		ce.log.WithField("remote_pk", s.pk).WithField("from", s.carrier).WithField("to", want).
			Info("carrier converge: session converged to preferred carrier")
		ce.clearCarrierFailure(s.pk)
		converged++
	}
	return converged
}

// UpgradeBrowserSessions is the browser's wss→WebTransport convergence, kept
// under its original name for the wasm converge ticker. It is now a thin
// wrapper over ConvergeCarriers, gated on the browser's WT-over-WS preference.
func (ce *Client) UpgradeBrowserSessions() int {
	if !prefersWTOverWS(ce.effectiveCarriers()) {
		return 0
	}
	return ce.ConvergeCarriers()
}

// carrierBackedOff reports whether a converge re-dial for this server landed on
// a less-preferred carrier (or failed) within carrierConvergeBackoff.
func (ce *Client) carrierBackedOff(pk cipher.PubKey) bool {
	ce.carrierFailMx.Lock()
	defer ce.carrierFailMx.Unlock()
	t, ok := ce.carrierFailAt[pk]
	return ok && time.Since(t) < carrierConvergeBackoff
}

func (ce *Client) noteCarrierFailure(pk cipher.PubKey, reason string) {
	ce.carrierFailMx.Lock()
	if ce.carrierFailAt == nil {
		ce.carrierFailAt = make(map[cipher.PubKey]time.Time)
	}
	if ce.carrierLastErr == nil {
		ce.carrierLastErr = make(map[cipher.PubKey]string)
	}
	ce.carrierFailAt[pk] = time.Now()
	ce.carrierLastErr[pk] = reason
	ce.carrierFailMx.Unlock()
}

func (ce *Client) clearCarrierFailure(pk cipher.PubKey) {
	ce.carrierFailMx.Lock()
	delete(ce.carrierFailAt, pk)
	delete(ce.carrierLastErr, pk)
	ce.carrierFailMx.Unlock()
}

// carrierNote returns the recorded reason the last convergence attempt for pk
// didn't reach its preferred carrier, or "" if none.
func (ce *Client) carrierNote(pk cipher.PubKey) string {
	ce.carrierFailMx.Lock()
	defer ce.carrierFailMx.Unlock()
	return ce.carrierLastErr[pk]
}

func pickCarrier(carriers []string, entry *disc.Entry) (network, addr string) {
	// A relay reached over a skywire route advertises only a skynet address; it
	// is dialable by exactly that carrier, whatever the preference list says.
	if strings.HasPrefix(entry.Server.Address, SkynetScheme) {
		return CarrierSkynet, entry.Server.Address
	}
	for _, c := range carriers {
		switch c {
		case CarrierWT:
			if entry.Server.AddressWT != "" {
				return CarrierWT, entry.Server.AddressWT
			}
		case CarrierWS:
			if entry.Server.AddressWS != "" {
				return CarrierWS, entry.Server.AddressWS
			}
		case CarrierQUIC:
			if entry.Protocol == "quic" && entry.Server.AddressUDP != "" {
				return CarrierQUIC, entry.Server.AddressUDP
			}
		case CarrierTCP:
			return CarrierTCP, entry.Server.Address
		}
	}
	// No configured carrier matched the server's advertised endpoints. Fall back
	// to a default ONLY to a carrier this client can actually dial. Empty Carriers
	// means "native default" (the historical QUIC-then-TCP behavior); a wss-only
	// browser client (Carriers=[WT,WS]) can dial neither raw QUIC nor TCP, so it
	// gets no carrier ("") and the caller surfaces a clear unreachable error
	// instead of a futile `dial tcp`/`dial udp`.
	nativeDefault := len(carriers) == 0
	if entry.Protocol == "quic" && entry.Server.AddressUDP != "" && (nativeDefault || hasCarrier(carriers, CarrierQUIC)) {
		return CarrierQUIC, entry.Server.AddressUDP
	}
	if nativeDefault || hasCarrier(carriers, CarrierTCP) {
		return CarrierTCP, entry.Server.Address
	}
	return "", ""
}

// ProtocolLabel renders a human-readable label for the protocol a client used
// to reach a dmsg server, given the carrier it dialed and that carrier's
// endpoint address. Every dmsg carrier is Noise-encrypted end to end above the
// byte pipe; the label names the underlying transport, and for the WebSocket
// carrier it distinguishes plain ws:// from TLS-secured wss:// by the endpoint
// scheme. An empty carrier (an accepted, server-side session) renders as
// "accepted".
func ProtocolLabel(carrier, addr string) string {
	switch carrier {
	case CarrierTCP:
		return "tcp"
	case CarrierWS:
		if isSecureURL(addr) {
			return "wss"
		}
		return "ws"
	case CarrierWT:
		return "webtransport"
	case CarrierQUIC:
		return "quic"
	case CarrierSkynet:
		return "skynet"
	case "":
		return "accepted"
	default:
		return carrier
	}
}

// isSecureURL reports whether addr is a TLS-secured websocket / https endpoint
// (wss:// or https://), used to distinguish wss from plain ws.
func isSecureURL(addr string) bool {
	a := strings.ToLower(strings.TrimSpace(addr))
	return strings.HasPrefix(a, "wss://") || strings.HasPrefix(a, "https://")
}

func (ce *Client) dialSession(ctx context.Context, entry *disc.Entry) (cs ClientSession, err error) {
	if ce.dialPaused.Load() {
		return ClientSession{}, ErrDialPaused
	}
	if entry == nil || entry.Server == nil {
		return ClientSession{}, errors.New("dmsg: entry has no server section")
	}
	ce.log.WithField("remote_pk", entry.Static).Debug("Dialing session...")

	if srv := inProcessServer(entry.Static); srv != nil && ce.conf.Callbacks.OnSessionDial(CarrierInProcess, "pipe") == nil {
		dSes, ierr := ce.dialSessionInProcess(srv, entry)
		if ierr == nil {
			ce.log.WithField("remote_pk", entry.Static).Info("in-process stream session initial")
			return ce.finishDialedSession(ctx, dSes, CarrierInProcess, "pipe", entry)
		}
		ce.conf.Callbacks.OnSessionDisconnect(CarrierInProcess, "pipe", ierr)
		ce.log.WithError(ierr).WithField("remote_pk", entry.Static).Debug("In-process session failed; dialing over the network")
	}

	// Pick the carrier from the client's ordered Carriers preference: the first
	// listed carrier the server advertises wins; empty/no-match falls back to the
	// default (QUIC when advertised, else TCP). The chosen carrier is dialed below
	// with a TCP fallback on failure.
	network, dialAddr := pickCarrier(ce.conf.Carriers, entry)
	if network == CarrierQUIC && ce.quicBackedOff(entry.Static) && entry.Server.Address != "" &&
		ce.canDialTCP() {
		ce.log.WithField("remote_pk", entry.Static).Debug("QUIC to this server is backed off; dialing TCP.")
		network, dialAddr = CarrierTCP, entry.Server.Address
	}
	if network == "" {
		// The server advertises no endpoint this client can dial (e.g. a browser,
		// which can only do wss/WebTransport, reaching a server whose entry carries
		// no AddressWS). Surface a clear error so the rendezvous tries another of
		// the peer's delegated servers rather than a futile raw dial.
		return ClientSession{}, fmt.Errorf("dmsg: no carrier for server %s dialable by this client (carriers=%v)", entry.Static, ce.conf.Carriers)
	}
	var dSes ClientSession

	// Trigger dial callback.
	if err := ce.conf.Callbacks.OnSessionDial(network, dialAddr); err != nil {
		return ClientSession{}, fmt.Errorf("session dial is rejected by callback: %w", err)
	}
	defer func() {
		if err != nil {
			// Trigger disconnect callback when dial fails.
			ce.conf.Callbacks.OnSessionDisconnect(network, dialAddr, err)
		}
	}()

	if network == "wt" {
		if dSes, err = ce.dialSessionWT(ctx, entry); err != nil {
			// WT dial failed. Prefer a WS fallback when this client allows WS and
			// the server advertises it — a browser (which prefers WT) has no TCP
			// fallback, so without this a single broken WT listener would strand it
			// even though the server also offers WS. Else fall back to TCP (native
			// tooling on a network that permits it). The ws/tcp blocks below run
			// when network is reassigned here.
			switch {
			case hasCarrier(ce.conf.Carriers, CarrierWS) && entry.Server.AddressWS != "":
				ce.log.WithError(err).Debugf("WT dial to %s failed, falling back to WS", entry.Static)
				network = CarrierWS
			case entry.Server.Address != "" && ce.canDialTCP():
				ce.log.WithError(err).Debugf("WT dial to %s failed, falling back to TCP", entry.Static)
				network = "tcp"
				dialAddr = entry.Server.Address
			default:
				return ClientSession{}, err
			}
		} else {
			ce.log.Infof("wt stream session initial for %s", dSes.RemotePK().String())
		}
	}
	if network == "ws" {
		if dSes, err = ce.dialSessionWS(ctx, entry); err != nil {
			// WS dial failed. Fall back to the server's TCP endpoint only when this
			// client is actually configured to dial TCP. Gating on Address=="" was
			// wrong: it assumed the js/wasm build never has a TCP address, but
			// DISCOVERY-resolved server entries DO carry one — so a browser
			// (Carriers=[WT,WS], no TCP) would fall back to a raw `dial tcp` it can
			// never satisfy ("connection refused"), instead of surfacing the WS
			// error so the rendezvous moves on to another of the peer's servers.
			if entry.Server.Address == "" || !ce.canDialTCP() {
				return ClientSession{}, err
			}
			ce.log.WithError(err).Debugf("WS dial to %s failed, falling back to TCP", entry.Static)
			network = "tcp"
			dialAddr = entry.Server.Address
		} else {
			ce.log.Infof("ws stream session initial for %s", dSes.RemotePK().String())
		}
	}
	if network == "quic" {
		if dSes, err = ce.dialSessionQUIC(ctx, entry); err != nil {
			// QUIC dial failed (e.g. UDP blocked by a firewall). Fall back to
			// the server's TCP endpoint, which a QUIC-advertising server also
			// listens on (dual-listen). Only if this client can actually dial TCP
			// (a browser can't) and the server has a TCP address.
			if entry.Server.Address == "" || !ce.canDialTCP() {
				return ClientSession{}, err
			}
			ce.log.WithError(err).Debugf("QUIC dial to %s failed, falling back to TCP", entry.Static)
			network = "tcp"
			dialAddr = entry.Server.Address
		} else {
			ce.log.Infof("quic stream session initial for %s", dSes.RemotePK().String())
		}
	}
	if network == "tcp" {
		var conn net.Conn
		proxyAddr, ok := ctx.Value("socks5_proxy").(string)
		if ok && proxyAddr != "" {
			socksDialer, err := proxy.SOCKS5("tcp", proxyAddr, nil, proxy.Direct)
			if err != nil {
				return ClientSession{}, fmt.Errorf("failed to create SOCKS5 dialer: %w", err)
			}
			conn, err = socksDialer.Dial(network, dialAddr)
			if err != nil {
				return ClientSession{}, fmt.Errorf("failed to dial through SOCKS5 proxy: %w", err)
			}
		} else {
			conn, err = net.DialTimeout(network, dialAddr, DialTimeout)
			if err != nil {
				return ClientSession{}, fmt.Errorf("failed to dial: %w", err)
			}
		}
		// TCP_NODELAY on the visor→dmsg-server TCP socket. The dmsg
		// session carries all dmsg streams (skypty traffic, dmsg-HTTP,
		// visor-RPC over dmsg, skychat, etc.). Without this, Nagle's
		// algorithm batches small writes — per-keystroke pty bytes
		// from the hypervisor UI's skypty hit 40–200ms of delay each,
		// felt as lag on every key press. dmsg streams demux many
		// logical flows onto one TCP conn; the demux-side throughput
		// gains of Nagle aren't material for skywire's mix, and the
		// interactive-latency loss is severe.
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			setTCPNoDelay(tcpConn)
		}

		if dSes, err = makeClientSession(&ce.EntityCommon, ce.porter, conn, entry.Static); err != nil {
			conn.Close() //nolint:errcheck,gosec
			return ClientSession{}, err
		}
		if entry.Protocol == "smux" {
			dSes.sm.smux, err = smux.Client(conn, SmuxConfig())
			if err != nil {
				conn.Close() //nolint:errcheck,gosec
				return ClientSession{}, err
			}
			ce.log.Infof("smux stream session initial for %s", dSes.RemotePK().String())
		} else {
			dSes.sm.yamux, err = yamux.Client(conn, YamuxConfig())
			if err != nil {
				conn.Close() //nolint:errcheck,gosec
				return ClientSession{}, err
			}
			ce.log.Infof("yamux stream session initial for %s", dSes.RemotePK().String())
		}
	}
	if network == CarrierSkynet {
		dialer := ce.sessionDialer()
		if dialer == nil {
			return ClientSession{}, fmt.Errorf("dmsg: server %s is reachable only over %s and this client has no session dialer", entry.Static, dialAddr)
		}
		conn, err := dialer(ctx, network, dialAddr)
		if err != nil {
			return ClientSession{}, fmt.Errorf("failed to dial %s: %w", dialAddr, err)
		}
		if dSes, err = makeClientSession(&ce.EntityCommon, ce.porter, conn, entry.Static); err != nil {
			conn.Close() //nolint:errcheck,gosec
			return ClientSession{}, err
		}
		if dSes.sm.yamux, err = yamux.Client(conn, YamuxConfig()); err != nil {
			conn.Close() //nolint:errcheck,gosec
			return ClientSession{}, err
		}
		ce.log.Infof("skynet stream session initial for %s", dSes.RemotePK().String())
	}

	return ce.finishDialedSession(ctx, dSes, network, dialAddr, entry)
}

// dialSessionOn dials entry over EXACTLY the given carrier — no fallback —
// and registers the session (newest-session-wins) only on success. The
// carrier-converge path needs this: dialSession's fallbacks would replace a
// healthy session with a same-carrier twin (newest-wins closes the original)
// whenever the preferred carrier was unreachable, churning every session the
// converge ticker touched.
func (ce *Client) dialSessionOn(ctx context.Context, entry *disc.Entry, carrier string) (ClientSession, error) {
	if ce.dialPaused.Load() {
		return ClientSession{}, ErrDialPaused
	}
	var (
		dSes     ClientSession
		err      error
		dialAddr string
	)
	switch carrier {
	case CarrierWT:
		dialAddr = entry.Server.AddressWT
	case CarrierWS:
		dialAddr = entry.Server.AddressWS
	case CarrierQUIC:
		dialAddr = entry.Server.AddressUDP
	default:
		return ClientSession{}, fmt.Errorf("dmsg: carrier %q not directly dialable", carrier)
	}
	if err = ce.conf.Callbacks.OnSessionDial(carrier, dialAddr); err != nil {
		return ClientSession{}, fmt.Errorf("session dial is rejected by callback: %w", err)
	}
	switch carrier {
	case CarrierWT:
		dSes, err = ce.dialSessionWT(ctx, entry)
	case CarrierWS:
		dSes, err = ce.dialSessionWS(ctx, entry)
	case CarrierQUIC:
		dSes, err = ce.dialSessionQUIC(ctx, entry)
	}
	if err != nil {
		ce.conf.Callbacks.OnSessionDisconnect(carrier, dialAddr, err)
		return ClientSession{}, err
	}
	return ce.finishDialedSession(ctx, dSes, carrier, dialAddr, entry)
}

// finishDialedSession is dialSession's registration tail, shared with
// dialSessionOn: stamp the carrier fields, install newest-session-wins under
// sessionsMx, and start the serve goroutine.
func (ce *Client) finishDialedSession(ctx context.Context, dSes ClientSession, network, dialAddr string, entry *disc.Entry) (ClientSession, error) {
	// Atomically: refuse-if-closed, replace-stale, store, and wg.Add(1)
	// under sessionsMx — pairs with Close which sets ce.closed under the
	// same lock before wg.Wait. The Add must happen-before any subsequent
	// Wait or sync.WaitGroup races (TestEnv race: Add at 159 vs Wait at
	// client.go:510). The setSessionCallback is invoked outside the lock
	// to match the previous setSession semantics.
	//
	// Newest-session-wins: if a session for this server PK already exists
	// it is almost certainly a stale half-dead session (the link died
	// without a clean close, so its serve loop is still parked in
	// AcceptStream and never freed the map slot). The old code REJECTED the
	// reconnect and kept the corpse — the visor stayed "connected" to a
	// server that could no longer carry an inbound bridged stream, so other
	// visors dialing through it hung for HandshakeTimeout and multihop route
	// setup starved on "dmsg error 202". Replace the predecessor and close
	// it; its serve goroutine then unwinds and calls delSession, which is
	// identity-checked so it cannot evict this live replacement.
	// Record the carrier actually used (after any WT→WS / *→TCP fallback above)
	// so Client.UpgradeBrowserSessions can later converge wss → WebTransport.
	// carrierAddr is the endpoint that carrier dialed, so callers can tell the
	// exact protocol used to reach this server (and ws:// from wss://).
	dSes.carrier = network
	dSes.carrierAddr = dialAddr
	// Whether this server can be upgraded wss → WT. Only these should have their
	// bootstrap wss dropped by UpgradeBrowserSessions; a non-WT server's wss just
	// re-dials wss on the next tick, churning the session (the 8/9-servers case).
	dSes.wtCapable = entry.Server.AddressWT != ""

	ce.sessionsMx.Lock()
	if ce.closed {
		ce.sessionsMx.Unlock()
		_ = dSes.Close() //nolint:errcheck
		return ClientSession{}, errors.New("client closed")
	}
	// A dial that was in flight when the pause began leaves no session up.
	if ce.dialPaused.Load() {
		ce.sessionsMx.Unlock()
		_ = dSes.Close() //nolint:errcheck
		return ClientSession{}, ErrDialPaused
	}
	old, hadOld := ce.sessions[dSes.RemotePK()]
	ce.sessions[dSes.RemotePK()] = dSes.SessionCommon
	ce.wg.Add(1)
	setSessCb := ce.setSessionCallback
	ce.sessionsMx.Unlock()

	if hadOld && old != dSes.SessionCommon {
		// Close the stale predecessor outside the lock (Close does IO).
		_ = old.Close() //nolint:errcheck
	}

	if setSessCb != nil {
		if err := setSessCb(ctx); err != nil {
			ce.log.
				WithField("func", "Client.dialSession").
				WithError(err).
				Warn("setSessionCallback returned non-nil error.")
		}
	}

	if dSes.carrier == CarrierSkynet {
		ce.log.WithField("relay", dSes.RemotePK()).Info("Attached to dmsg relay.")
	}
	started := time.Now()
	go func() {
		defer ce.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				ce.log.Warnf("recovered panic in session serve goroutine: %v", r)
			}
		}()
		ce.log.WithField("remote_pk", dSes.RemotePK()).Debug("Serving session.")
		err := dSes.serve()
		ce.logSessionEnd(dSes, started, err)
		// Hold sesMx across the done-check AND the errCh send so it is atomic
		// with Close()'s sesMx-guarded close(ce.errCh): either we send before
		// errCh is closed, or we observe done closed and skip the send.
		// Checking done unlocked (the prior code) raced Close -> send on a
		// closed channel -> recovered panic + skipped delSession/disconnect.
		ce.sesMx.Lock()
		if isClosed(ce.done) {
			ce.sesMx.Unlock()
		} else if dSes.wasReaped() {
			// The idle-session reaper closed this session on purpose. Neither
			// wake the Serve loop nor note the server as lost: either re-dials
			// it (redialLostSession, or the fall-through to EnsureSession after
			// an errCh wake) and undoes the trim. The floor is intact by
			// construction, since the reaper never takes the count below
			// MinSessions.
			ce.sesMx.Unlock()
			ce.delSession(ctx, dSes.RemotePK(), dSes.SessionCommon)
		} else {
			select {
			case ce.errCh <- fmt.Errorf("failed to serve dialed session to %s: %v", dSes.RemotePK(), err):
			default:
			}
			ce.sesMx.Unlock()
			if dSes.carrier == CarrierQUIC {
				if time.Since(started) < quicShortSession {
					ce.noteQUICShortSession(dSes.RemotePK())
				} else {
					ce.noteQUICSessionOK(dSes.RemotePK())
				}
			}
			// Identity-checked: a newer reconnect may have already
			// replaced this session in the map (newest-session-wins);
			// deleting by PK alone would evict that live successor.
			ce.delSession(ctx, dSes.RemotePK(), dSes.SessionCommon)
			// Remember which server we just lost so the Serve loop re-dials
			// THIS server before moving to a different one (#4086).
			if dSes.carrier == CarrierSkynet {
				// A relay session is re-derived from the nominee list, not re-dialed
				// as a lost server (its entry is synthetic — a lookup would 404). One
				// that died within its probation was refused after the handshake
				// (the acceptor's allow check runs on the proven key): back the
				// nominee off instead of re-dialing it on every loss.
				if time.Since(started) < relayProbation {
					ce.noteRelayFailure(dSes.RemotePK(), relayFailureBackoff)
				}
			} else {
				ce.noteLostSession(dSes.RemotePK())
			}
		}

		// Trigger disconnect callback.
		ce.conf.Callbacks.OnSessionDisconnect(network, dialAddr, err)
	}()

	return dSes, nil
}

// dialSessionQUIC (the QUIC client dial) lives in quic_native.go (//go:build
// !tinygo); the TinyGo build has a stub in quic_stub.go that errors so the dial
// falls back to TCP/WS.

// Session obtains an established session.
func (ce *Client) Session(pk cipher.PubKey) (ClientSession, bool) {
	return ce.clientSession(ce.porter, pk)
}

// quicShortSession is how long a QUIC session has to live to count as having
// worked. One that ends sooner — the remote closed it as "no stream opened",
// or it never carried a frame — was not a session at all. After
// quicShortSessionStrikes of those in a row the server is dialed over TCP for
// quicBackoff before QUIC is tried again. Without this the client redialed
// QUIC to the same server every 30 s forever: the QUIC handshake itself had
// succeeded, so the dial-failure fallback to TCP never fired, and nothing
// else ever said "this carrier is not working here".
const (
	quicShortSession        = 45 * time.Second
	quicShortSessionStrikes = 2
)

// quicBackoff is how long a server stays on TCP after its QUIC sessions kept
// dying young. A var so a test can expire it.
var quicBackoff = carrierConvergeBackoff

// noteQUICShortSession records a QUIC session to pk that died young.
func (ce *Client) noteQUICShortSession(pk cipher.PubKey) {
	ce.convMx.Lock()
	defer ce.convMx.Unlock()
	if ce.quicStrikes == nil {
		ce.quicStrikes = make(map[cipher.PubKey]int)
		ce.quicBadUntil = make(map[cipher.PubKey]time.Time)
	}
	ce.quicStrikes[pk]++
	if ce.quicStrikes[pk] < quicShortSessionStrikes {
		return
	}
	ce.quicStrikes[pk] = 0
	ce.quicBadUntil[pk] = time.Now().Add(quicBackoff)
	ce.log.WithField("remote_pk", pk).WithField("for", quicBackoff.String()).
		Warn("QUIC sessions to this dmsg server keep dying young; dialing it over TCP for a while.")
}

// noteQUICSessionOK records a QUIC session to pk that lived long enough to
// have worked, clearing its strikes.
func (ce *Client) noteQUICSessionOK(pk cipher.PubKey) {
	ce.convMx.Lock()
	if ce.quicStrikes != nil {
		delete(ce.quicStrikes, pk)
	}
	ce.convMx.Unlock()
}

// quicBackedOff reports whether pk is currently to be dialed over TCP rather
// than QUIC.
func (ce *Client) quicBackedOff(pk cipher.PubKey) bool {
	ce.convMx.RLock()
	defer ce.convMx.RUnlock()
	until, ok := ce.quicBadUntil[pk]
	return ok && time.Now().Before(until)
}

// logSessionEnd says why a session to a server ended: reaped while idle,
// replaced by a newer session to the same server, or lost.
func (ce *Client) logSessionEnd(dSes ClientSession, started time.Time, err error) {
	if isClosed(ce.done) {
		return
	}
	reason := "lost"
	if dSes.wasReaped() {
		reason = "reaped while idle"
	} else {
		ce.sessionsMx.Lock()
		cur, ok := ce.sessions[dSes.RemotePK()]
		ce.sessionsMx.Unlock()
		if ok && cur != dSes.SessionCommon {
			reason = "replaced by a newer session"
		}
	}
	ce.log.WithField("remote_pk", dSes.RemotePK()).
		WithField("carrier", dSes.carrier).
		WithField("lived", time.Since(started).Round(time.Second).String()).
		WithError(err).
		Info("dmsg session ended: " + reason)
}

// PQRebind sends rebind to the primary discovery (docs/design/pq-identity.md
// §5). Once the discovery accepts it, this client publishes the new binding.
func (ce *Client) PQRebind(ctx context.Context, rebind *pqbinding.Rebind) error {
	ce.convMx.RLock()
	live := ce.liveDisc
	ce.convMx.RUnlock()
	var rebinder disc.PQRebinder
	for _, dc := range []disc.APIClient{live, ce.dc} {
		if r, ok := dc.(disc.PQRebinder); ok {
			rebinder = r
			break
		}
	}
	if rebinder == nil {
		return errors.New("this dmsg client's discovery cannot take a pq rebind")
	}
	if err := rebinder.PQRebind(ctx, rebind); err != nil {
		return err
	}
	ce.SetPQBinding(rebind.Binding)
	ce.nudgeEntryUpdate()
	return nil
}

// PQChain fetches pk's chain from the primary discovery: the inception binding
// and every rebind since (docs/design/pq-identity.md §3). The chain is not
// verified.
func (ce *Client) PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error) {
	ce.convMx.RLock()
	live := ce.liveDisc
	ce.convMx.RUnlock()
	for _, dc := range []disc.APIClient{live, ce.dc} {
		if r, ok := dc.(disc.PQChainReader); ok {
			return r.PQChain(ctx, pk)
		}
	}
	return nil, errors.New("this dmsg client's discovery cannot serve a pq chain")
}
