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
)

// EnsureAndObtainSession returns or dials a session. sesMx is not held over lookup or dial,
// and entryCache is used first, to avoid deadlock and recursion.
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
	// Re-check after re-locking, since another goroutine may have connected during the lookup.
	if dSes, ok := ce.clientSession(ce.porter, srvPK); ok {
		ce.sesMx.Unlock()
		return dSes, nil
	}
	ce.sesMx.Unlock()
	// Dial without sesMx, since self-hosted discovery can re-enter here and deadlock.
	// dialSessionOnce coalesces racing callers.
	return ce.dialSessionOnce(ctx, srvEntry)
}

// sessionDialFlight is one in-flight session dial to a server, shared by every
// caller that asked for that server while it was running.
type sessionDialFlight struct {
	done chan struct{}
	ses  ClientSession
	err  error
}

// sessionDialFlightWait bounds waiting on another caller's dial, after which a caller dials
// itself instead of blocking forever.
var sessionDialFlightWait = DialTimeout + 2*HandshakeTimeout

// dialSessionOnce allows one dial per server, since a duplicate evicts the first at both
// ends. It covers only the dial, not the lookup.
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
			if ctx.Err() == nil && (errors.Is(fl.err, context.Canceled) || errors.Is(fl.err, context.DeadlineExceeded)) {
				return ce.dialSessionOnce(ctx, entry) // the other caller gave up, not this one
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

	// Publish the result before dropping the flight, so no second leader dials a duplicate.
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
	// Copy the entry, since callers share it and changing Protocol in place would race.
	e := *entry
	// Override Protocol only when configured, or an empty value erases "quic" and every dial
	// downgrades to TCP.
	if ce.conf.Protocol != "" {
		e.Protocol = ce.conf.Protocol
	}
	// Dial without sesMx, which the dial path can re-enter, and coalesce so two dials do not
	// evict each other.
	_, err := ce.dialSessionOnce(ctx, &e)
	return err
}

// rankOfCarrier returns c's index in the preference (lower is better), or -1 if not listed.
func rankOfCarrier(carriers []string, c string) int {
	for i, x := range carriers {
		if x == c {
			return i
		}
	}
	return -1
}

// canDialTCP reports whether TCP is allowed: listed, or the list is empty. hasCarrier alone
// is false for an empty list, which blocked fallback.
func (ce *Client) canDialTCP() bool {
	return len(ce.conf.Carriers) == 0 || hasCarrier(ce.conf.Carriers, CarrierTCP)
}

func hasCarrier(carriers []string, c string) bool {
	return slices.Contains(carriers, c)
}

// prefersWTOverWS reports whether WebTransport is listed before WebSocket, as in browsers
// that drop wss once WT is up.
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
	// carrierConvergeBackoff is how long a failed or worse converge re-dial is not retried, to
	// avoid churn.
	carrierConvergeBackoff = 5 * time.Minute
)

// SessionCarrier describes a session's carrier for the convergence CLI. Preferred is the
// best advertised carrier, or empty.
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

// SetLiveDiscovery sets a live-only client for convergence, since the static seed in ce.dc
// shadows rotating WT/QUIC endpoints.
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
	return getServerEntry(ctx, ce.primaryDiscovery(), pk)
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

// ConvergeCarriers re-dials sessions onto each server's best preferred carrier, using live
// discovery and backing off failures. It returns the number upgraded.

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
		// Only upgrade, when both carriers are listed and the target ranks higher. Never downgrade
		// an unlisted current carrier.
		wantRank := rankOfCarrier(carriers, want)
		curRank := rankOfCarrier(carriers, s.carrier)
		if wantRank < 0 || curRank < 0 || wantRank >= curRank {
			continue
		}
		// Use dialSessionOn with no fallback, or a failed WT attempt replaces the healthy wss
		// session with a twin every tick.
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

// UpgradeBrowserSessions converges the browser from wss to WebTransport, gated on its
// WT-over-WS preference.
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
	// With no matching carrier, fall back only if dialable. An empty list is the native default,
	// and a browser gets "" for a clear error.
	nativeDefault := len(carriers) == 0
	if entry.Protocol == "quic" && entry.Server.AddressUDP != "" && (nativeDefault || hasCarrier(carriers, CarrierQUIC)) {
		return CarrierQUIC, entry.Server.AddressUDP
	}
	if nativeDefault || hasCarrier(carriers, CarrierTCP) {
		return CarrierTCP, entry.Server.Address
	}
	return "", ""
}

// ProtocolLabel labels the carrier used to reach a server, telling wss from ws by address.
// An empty carrier is "accepted".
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

	if entry, err = ce.listedServer(entry); err != nil {
		return ClientSession{}, err
	}

	// The first advertised carrier in the preference wins, else QUIC then TCP, with TCP fallback
	// on dial failure.
	network, dialAddr := pickCarrier(ce.conf.Carriers, entry)
	if network == CarrierQUIC && ce.quicBackedOff(entry.Static) && entry.Server.Address != "" &&
		ce.canDialTCP() {
		ce.log.WithField("remote_pk", entry.Static).Debug("QUIC to this server is backed off; dialing TCP.")
		network, dialAddr = CarrierTCP, entry.Server.Address
	}
	if network == "" {
		// No dialable endpoint, so return a clear error and let rendezvous try another server.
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
			// On WT failure prefer WS if allowed and advertised, since a browser has no TCP, else TCP.
			// The blocks below handle the new network.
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
			// Fall back to TCP only if this client can dial it. Browsers also see TCP addresses in
			// discovery entries.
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
			// QUIC failed, perhaps UDP is blocked, so fall back to TCP if this client can dial it.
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
			dialCtx, cancel := context.WithTimeout(ctx, DialTimeout)
			conn, err = socksDialer.(proxy.ContextDialer).DialContext(dialCtx, network, dialAddr)
			cancel()
			if err != nil {
				return ClientSession{}, fmt.Errorf("failed to dial through SOCKS5 proxy: %w", err)
			}
		} else {
			conn, err = net.DialTimeout(network, dialAddr, DialTimeout)
			if err != nil {
				return ClientSession{}, fmt.Errorf("failed to dial: %w", err)
			}
		}
		// Set TCP_NODELAY, or Nagle delays small writes such as pty keystrokes by 40-200ms.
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

// dialSessionOn dials exactly one carrier and registers only on success, so convergence
// cannot replace a healthy session with a fallback twin.
func (ce *Client) dialSessionOn(ctx context.Context, entry *disc.Entry, carrier string) (ClientSession, error) {
	if ce.dialPaused.Load() {
		return ClientSession{}, ErrDialPaused
	}
	entry, err := ce.listedServer(entry)
	if err != nil {
		return ClientSession{}, err
	}
	var (
		dSes     ClientSession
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

// finishDialedSession records the carrier, installs the session (newest wins) under
// sessionsMx and starts serving.
func (ce *Client) finishDialedSession(ctx context.Context, dSes ClientSession, network, dialAddr string, entry *disc.Entry) (ClientSession, error) {
	// Check closed, replace and wg.Add under sessionsMx, pairing with Close. Newest wins, since
	// the old session is likely half-dead. Keep the carrier used.
	dSes.carrier = network
	dSes.carrierAddr = dialAddr
	// Only WT-capable servers may have their wss dropped by UpgradeBrowserSessions, else it just
	// churns.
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
		// Take the session out before waking Serve, which otherwise still counts it and parks.
		// By identity, so a newer reconnect is not evicted.
		removed := ce.sessionRemove(dSes.RemotePK(), dSes.SessionCommon)
		if dSes.carrier != CarrierSkynet && !dSes.wasReaped() {
			// Serve re-dials THIS server before moving to a different one (#4086).
			ce.noteLostSession(dSes.RemotePK())
		}
		// Hold sesMx over the done check and errCh send, so Close cannot close errCh in between.
		ce.sesMx.Lock()
		if isClosed(ce.done) {
			ce.sesMx.Unlock()
		} else if dSes.wasReaped() {
			// The reaper closed this session, so neither wake Serve nor mark it lost, else it is
			// re-dialed.
			ce.sesMx.Unlock()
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
			// Relay entries are synthetic and never re-dialed as lost. One that dies within probation
			// was refused, so back its nominee off.
			if dSes.carrier == CarrierSkynet && time.Since(started) < relayProbation {
				ce.noteRelayFailure(dSes.RemotePK(), relayFailureBackoff)
			}
		}
		if removed && !isClosed(ce.done) {
			ce.sessionRemoved(ctx)
		}

		// Trigger disconnect callback.
		ce.conf.Callbacks.OnSessionDisconnect(network, dialAddr, err)
	}()

	return dSes, nil
}

// dialSessionQUIC is in quic_native.go. The TinyGo stub in quic_stub.go errors, so the dial
// falls back to TCP or WS.

// Session obtains an established session.
func (ce *Client) Session(pk cipher.PubKey) (ClientSession, bool) {
	return ce.clientSession(ce.porter, pk)
}

// quicShortSession is the minimum lifetime of a working QUIC session. After
// quicShortSessionStrikes short ones, TCP is used for quicBackoff.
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
