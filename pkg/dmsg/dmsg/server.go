// Package dmsg pkg/dmsg/dmsg/server.go c1-net-dmsg
package dmsg

import (
	"context"
	"errors"
	"maps"
	"net"
	"sync"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// ErrClosed is returned when an operation is attempted on a closed server.
var ErrClosed = errors.New("server closed")

// PeerEntry represents a peer dmsg server to connect to.
type PeerEntry struct {
	PK   cipher.PubKey
	Addr string
}

// ServerConfig configues the Server
type ServerConfig struct {
	MaxSessions    int
	UpdateInterval time.Duration
	AuthPassphrase string
	Peers          []PeerEntry

	// Version, when non-empty, is advertised as this server's discovery
	// entry Version (disc.Entry.Version) in place of the vestigial "0.0.1"
	// protocol constant — nothing checks the entry version for protocol
	// compatibility (only that it is non-empty), so the field is free to
	// carry the server's real build version, which then shows in the
	// discovery /all_servers listing and `skywire cli mdisc servers`. The
	// caller (pkg/services/dmsgsrv) sets it to buildinfo.Version(), keeping
	// pkg/dmsg decoupled from skywire's buildinfo. Empty preserves "0.0.1".
	Version string

	// AcceptedPeerPKs optionally restricts which servers may announce
	// themselves as forwardable peers over an inbound link. Empty (the
	// default) accepts any announcer — every dmsg server is a relay
	// surface. Peer relaying is always on and cannot be disabled; this
	// allowlist only narrows *who* may be filed as a peer.
	AcceptedPeerPKs []cipher.PubKey

	// MaxPeerLinks bounds the number of concurrent peer sessions (inbound
	// announced + configured outbound) so an always-open relay surface
	// can't accumulate unbounded peer links. Zero uses DefaultMaxPeerLinks.
	MaxPeerLinks int
	// MaxRelayedStreams bounds the number of concurrent streams this
	// server relays on behalf of a peer (either direction of a peer
	// bridge), so relaying for others can't be turned into an amplifier.
	// Zero uses DefaultMaxRelayedStreams. Local client↔client bridging on
	// this same server is unaffected — only peer-relayed streams count.
	MaxRelayedStreams int

	// AcceptRelayedRequests lets a CLIENT session carry stream requests whose
	// source key is not the session's own: a visor forwarding a request on
	// another key's behalf over its own session (#4484 stage 3, dmsg over
	// skynet through a host). The request is still signed by, and verified
	// against, its source key, so the relaying session cannot impersonate
	// anyone; what it spends is this server's relay capacity, charged like a
	// peer bridge. Peer sessions carry foreign sources regardless.
	AcceptRelayedRequests bool
}

// DefaultServerConfig returns the default server config.
func DefaultServerConfig() *ServerConfig {
	return &ServerConfig{
		MaxSessions:           DefaultMaxSessions,
		UpdateInterval:        DefaultUpdateInterval,
		MaxPeerLinks:          DefaultMaxPeerLinks,
		MaxRelayedStreams:     DefaultMaxRelayedStreams,
		AcceptRelayedRequests: true,
	}
}

// Server represents a dsmg server entity.
type Server struct {
	EntityCommon

	m metrics.Metrics

	ready     chan struct{} // Closed once dmsg.Server is serving.
	readyOnce sync.Once

	done chan struct{}
	once sync.Once
	wg   sync.WaitGroup

	// Public TCP address which the dmsg server advertises itself as.
	// This should only be set once. Once set, addrDone closes.
	//
	// addr is the IPv4 endpoint (legacy single-stack contract); addrV6
	// is the optional IPv6 endpoint, set independently via
	// SetAdvertisedAddrV6 before Serve when the operator wants the
	// server discoverable over both families. Empty addrV6 keeps the
	// pre-#1525 single-stack behavior — disc.Server.AddressV6 stays
	// empty and v4-only clients see no change.
	addr     string
	addrV6   string
	addrDone chan struct{}

	maxSessions int

	authPassphrase string

	// Peer server mesh support.
	peers          []PeerEntry
	peerPKs        map[cipher.PubKey]struct{} // set of known peer server PKs
	peerSessions   map[cipher.PubKey]*SessionCommon
	peerSessionsMx sync.Mutex

	// Inbound peer-announcement support. Peer relaying is always on; a
	// server always announces on its outbound peer links and always
	// honors inbound announcements, bounded by maxPeerLinks and the
	// optional acceptedPeerPKs allowlist.
	acceptedPeerPKs map[cipher.PubKey]struct{} // allowlist; empty = accept any
	maxPeerLinks    int
}

// GeoLookupFunc returns geolocation data for the given IP. Returns
// zero values when the IP is non-public or the lookup fails — the
// caller passes the zero values straight through into the response
// and the dmsg client falls back to a local lookup on its end.
type GeoLookupFunc func(ip net.IP) (country, region string, lat, lon float64)

// SetGeoLookup registers an IP-to-geo lookup function. The function
// is called by the IP-info stream handler when the request has
// GeoInfo=true, so dmsg clients can get their public IP and its
// geolocation in one round-trip. Pass nil to disable. cmd/dmsg/dmsg-
// server wires the embedded MaxMind DB; pkg/dmsg/dmsg deliberately
// does not import pkg/geoip to avoid pulling the 62MB embedded DB
// into every dmsg-using binary.
func (s *Server) SetGeoLookup(fn GeoLookupFunc) {
	s.geoLookup = fn
}

// NewServer creates a new dmsg server entity.
func NewServer(pk cipher.PubKey, sk cipher.SecKey, dc disc.APIClient, conf *ServerConfig, m metrics.Metrics) *Server {
	if conf == nil {
		conf = DefaultServerConfig()
	}
	if m == nil {
		m = metrics.NewEmpty()
	}
	log := logging.MustGetLogger("dmsg_server")

	s := new(Server)
	s.EntityCommon.init(pk, sk, dc, log, conf.UpdateInterval)
	s.EntityCommon.serverVersion = conf.Version
	s.m = m
	s.ready = make(chan struct{})
	s.done = make(chan struct{})
	s.addrDone = make(chan struct{})
	s.maxSessions = conf.MaxSessions
	s.setSessionCallback = func(_ context.Context) error {
		s.nudgeEntryUpdate()
		return nil
	}
	s.delSessionCallback = func(_ context.Context) error {
		s.nudgeEntryUpdate()
		return nil
	}
	s.authPassphrase = conf.AuthPassphrase

	// Initialize peer mesh.
	s.peers = conf.Peers
	s.peerPKs = make(map[cipher.PubKey]struct{}, len(conf.Peers))
	for _, p := range conf.Peers {
		s.peerPKs[p.PK] = struct{}{}
	}
	s.peerSessions = make(map[cipher.PubKey]*SessionCommon)
	s.peerSessionsFunc = func() []*SessionCommon {
		s.peerSessionsMx.Lock()
		defer s.peerSessionsMx.Unlock()
		sessions := make([]*SessionCommon, 0, len(s.peerSessions))
		for _, ses := range s.peerSessions {
			sessions = append(sessions, ses)
		}
		return sessions
	}

	// Peer relaying is always on: a server always announces itself as a
	// forwardable peer over its outbound links, and always promotes an
	// accepted inbound announcement into peerSessions. Bounded by
	// maxPeerLinks (link count) and the optional acceptedPeerPKs
	// allowlist; there is no on/off toggle.
	s.maxPeerLinks = conf.MaxPeerLinks
	if s.maxPeerLinks <= 0 {
		s.maxPeerLinks = DefaultMaxPeerLinks
	}
	s.acceptedPeerPKs = make(map[cipher.PubKey]struct{}, len(conf.AcceptedPeerPKs))
	for _, pk := range conf.AcceptedPeerPKs {
		s.acceptedPeerPKs[pk] = struct{}{}
	}
	s.EntityCommon.acceptPeerAnnouncements = true
	s.EntityCommon.acceptRelayedRequests = conf.AcceptRelayedRequests
	s.EntityCommon.maxRelayedStreams = conf.MaxRelayedStreams
	if s.EntityCommon.maxRelayedStreams <= 0 {
		s.EntityCommon.maxRelayedStreams = DefaultMaxRelayedStreams
	}
	s.EntityCommon.peerAnnounceAllowedFunc = func(remotePK cipher.PubKey) bool {
		s.peerSessionsMx.Lock()
		defer s.peerSessionsMx.Unlock()
		// Bound the number of peer links so an always-open relay surface
		// can't accumulate unbounded inbound peers.
		if len(s.peerSessions) >= s.maxPeerLinks {
			return false
		}
		if len(s.acceptedPeerPKs) == 0 {
			return true // empty allowlist = accept any announcer
		}
		_, ok := s.acceptedPeerPKs[remotePK]
		return ok
	}
	s.EntityCommon.promoteToPeerFunc = s.addAcceptedPeerSession

	return s
}

// PeerServer reports whether pk is a known peer SERVER rather than a client.
// Exported so a co-resident visor can separate the two when it reports what
// its in-process server is holding: a server-to-server link counted as a
// client makes the server look busier than it is.
func (s *Server) PeerServer(pk cipher.PubKey) bool { return s.isPeerPK(pk) }

// GetSessions returns underlying sessions map.
func (s *Server) GetSessions() map[cipher.PubKey]*SessionCommon {
	s.sessionsMx.Lock()
	defer s.sessionsMx.Unlock()

	sessions := make(map[cipher.PubKey]*SessionCommon, len(s.sessions))
	maps.Copy(sessions, s.sessions)

	return sessions
}

const (
	// entryDeleteTimeout keeps a discovery that does not answer from holding Close.
	entryDeleteTimeout = 5 * time.Second
	// acceptErrorPause is the wait after a passing accept error, such as having no
	// free file descriptor.
	acceptErrorPause = 200 * time.Millisecond
)

// Close implements io.Closer
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.once.Do(func() {
		close(s.done)
		s.wg.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), entryDeleteTimeout)
		defer cancel()
		closeErr = s.delEntry(ctx)
		if closeErr != nil {
			s.log.Warn("Cannot delete entry from db.")
		}
	})
	return closeErr
}

// Serve serves the server.
func (s *Server) Serve(lis net.Listener, addr string) error {
	s.SetAdvertisedAddr(lis, &addr)

	log := s.log.
		WithField("advertised_addr", addr).
		WithField("local_pk", s.pk)

	log.Info("Serving server.")
	select {
	case <-s.done:
		return ErrClosed
	default:
		s.wg.Add(1)
	}
	defer func() {
		log.Info("Stopped server.")
		s.wg.Done()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-s.done
		cancel()
		log.WithError(lis.Close()).Info("Stopping server...")
	}()

	// Publish this server's discovery entry in the BACKGROUND. startUpdateEntryLoop
	// blocks on a Retrier that registers over dmsg-HTTP, which needs an upstream
	// dmsg session — which at cold-start needs THIS server (and its peers) to be
	// accepting first. Gating Accept on it is a circular, fleet-wide cold-start
	// trap: every dmsg-server blocks on a registration that can only succeed once
	// servers are already accepting, so nobody is ever first. Start Accept
	// immediately; registration completes on its own once dmsg-disc dials in (it
	// connects to its configured server set — see dmsgdisc.connectConfiguredServers)
	// and a session exists. Same shape as the buildTransitDmsg cold-start fix one
	// layer up — accepting before being registered is safe: the listener only
	// needs the bound socket, and configured/embedded peers reach us without a
	// discovery entry.
	// wg-track this goroutine (and the periodic loop it spawns) so Close's
	// s.wg.Wait() joins them BEFORE delEntry. Otherwise a still-draining
	// updateServerEntry (PutEntry) can land AFTER delEntry, leaving a zombie
	// discovery entry that advertises a now-dead server — the exact
	// "advertised but unreachable" shape that starves route setup.
	s.wg.Go(func() {
		if err := s.startUpdateEntryLoop(ctx); err != nil {
			s.log.WithError(err).Error("server entry-publish loop exited")
		}
	})

	s.connectToPeers(ctx)

	log.Info("Accepting sessions...")
	s.readyOnce.Do(func() { close(s.ready) })
	for {
		conn, err := lis.Accept()
		if err != nil {
			// If server is closed, there is no error to report.
			if isClosed(s.done) {
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Temporary() { //nolint:staticcheck // as net/http does
				log.WithError(err).Warn("Cannot accept a connection now, trying again.")
				select {
				case <-s.done:
					return nil
				case <-time.After(acceptErrorPause):
				}
				continue
			}
			return err
		}
		// TCP_NODELAY on accepted visor sessions — symmetric with the
		// dial-side fix in client_sessions.go. Without matching it
		// here, response packets from server to visor would still
		// Nagle-batch even if the visor's outbound side was clean.
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			setTCPNoDelay(tcpConn)
		}

		if s.SessionCount() >= s.maxSessions {
			s.log.
				WithField("max_sessions", s.maxSessions).
				WithField("remote_tcp", conn.RemoteAddr()).
				Debug("Max sessions is reached, but still accepting so clients who delegated us can still listen.")
		}

		s.wg.Add(1)
		go func(conn net.Conn) {
			defer s.wg.Done()
			defer func() {
				if err := recover(); err != nil {
					log.Warnf("panic in handleSession: %+v", err)
				}
			}()
			s.handleSession(conn)
		}(conn)
	}
}

func (s *Server) startUpdateEntryLoop(ctx context.Context) error {
	err := netutil.NewDefaultRetrier(s.log).Do(ctx, func() error {
		// updateServerEntry takes sessionsMx internally only for the
		// session-count snapshot; do NOT hold it across this call —
		// see the comment in EntityCommon.updateServerEntry.
		return s.updateServerEntry(ctx, s.AdvertisedAddr(), s.AdvertisedAddrV6(), s.maxSessions, s.authPassphrase)
	})
	if err != nil {
		return err
	}

	// wg-track the periodic update loop too. The Add happens while the parent
	// (the wg-tracked goroutine in Serve) is still running, so the count never
	// reaches zero between the handoff — Close's Wait joins this loop before
	// delEntry, so a periodic PutEntry can't resurrect a just-deleted entry.
	s.wg.Go(func() {
		s.updateServerEntryLoop(ctx, s.AdvertisedAddr(), s.AdvertisedAddrV6(), s.maxSessions, s.authPassphrase)
	})
	return nil
}

// AdvertisedAddr returns the TCP address in which the dmsg server is advertised by.
// This is the TCP address that should be contained within the dmsg discovery entry of this server.
func (s *Server) AdvertisedAddr() string {
	<-s.addrDone
	return s.addr
}

// AdvertisedAddrV6 returns the optional IPv6 TCP address the dmsg server
// is advertised as. Empty when the server hasn't been configured for
// IPv6 (the default — preserves the pre-#1525 single-stack contract).
// Does NOT block on addrDone: v6 advertisement is independent of the
// primary v4 advertisement and may legitimately remain empty.
func (s *Server) AdvertisedAddrV6() string {
	return s.addrV6
}

// AddDiscovery registers an additional dmsg-discovery this server
// should publish its entry to. advertisedAddr, when non-empty,
// overrides the server's default AdvertisedAddr() for THIS discovery
// only — useful for advertising a LAN address to a local discovery
// and a public address to an internet discovery. discPK, when set,
// lets the server recognize an inbound DMSG session originated by
// this discovery and trigger an immediate registration push.
//
// Safe to call before or after Serve. Subsequent updateServerEntry
// iterations pick up the new endpoint automatically.
func (s *Server) AddDiscovery(client disc.APIClient, advertisedAddr string, discPK cipher.PubKey) {
	s.addDiscovery(client, advertisedAddr, "", discPK)
}

// AddDiscoveryDualStack is the dual-stack variant of AddDiscovery —
// adds an additional v6 endpoint advertised to this discovery alongside
// advertisedAddr. Empty advertisedAddrV6 is equivalent to calling
// AddDiscovery (v4-only for this endpoint). Use this when the same
// server should expose distinct {v4, v6} addresses to a particular
// discovery (e.g. LAN-v6 to a local discovery while still v4-public
// elsewhere).
func (s *Server) AddDiscoveryDualStack(client disc.APIClient, advertisedAddr, advertisedAddrV6 string, discPK cipher.PubKey) {
	s.addDiscovery(client, advertisedAddr, advertisedAddrV6, discPK)
}

// SetDiscoveryClients replaces the underlying disc.APIClient on each
// configured discovery endpoint, preserving advertised addresses and
// PKs. The lengths must match the current endpoint count, otherwise
// the call is a no-op. Used to upgrade plain HTTP clients to
// dmsgfirst-wrapped clients once the server's outbound dmsg.Client is
// available — registration then prefers DMSG over HTTP, which keeps
// the server reachable from local discoveries when the public internet
// is unavailable.
func (s *Server) SetDiscoveryClients(clients []disc.APIClient) {
	s.setDiscoveryClients(clients)
}

// SetAdvertisedAddr sets the advertised TCP address in which the dmsg server is advertised by.
// This should only be called once.
func (s *Server) SetAdvertisedAddr(lis net.Listener, addr *string) {
	if *addr == "" {
		s.log.Warn("We are using a local addr as the advertised addr. This should only be done in a local test env.")
		*addr = lis.Addr().String()
		if disc.AddressUnspecified(*addr) {
			s.log.WithField("listen_addr", *addr).Warn("No public address is set and the listener is bound to all interfaces, so the server is not registered in discovery.")
		}
	}
	s.addr = *addr
	close(s.addrDone)
}

// SetAdvertisedAddrV6 sets the optional IPv6 advertised address. Must
// be called BEFORE Serve so the first updateServerEntry tick already
// carries the v6 endpoint. Empty addr is a no-op (leaves the server
// IPv4-only). Independent of SetAdvertisedAddr — they can be called in
// either order, and the absence of a v6 SetAdvertisedAddrV6 call is
// the default "no v6 advertisement" behavior for backward compat.
func (s *Server) SetAdvertisedAddrV6(addr string) {
	s.addrV6 = addr
}

// Ready returns a chan which blocks until the server begins serving.
func (s *Server) Ready() <-chan struct{} {
	return s.ready
}

func (s *Server) connectToPeers(ctx context.Context) {
	// Connect to statically configured peers.
	for _, peer := range s.peers {
		s.wg.Add(1)
		go func(peer PeerEntry) {
			defer s.wg.Done()
			s.maintainPeerConnection(ctx, peer)
		}(peer)
	}

	// Periodically discover other servers from discovery and peer with them.
	s.wg.Go(func() {
		s.discoverAndConnectPeers(ctx)
	})
}

// discoverAndConnectPeers periodically queries discovery for all servers
// and establishes peer connections to any that aren't already connected.
func (s *Server) discoverAndConnectPeers(ctx context.Context) {
	activePeers := make(map[cipher.PubKey]discoveredPeer)

	// Initial delay to let the server register itself first.
	select {
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
		return
	}

	ticker := time.NewTicker(s.updateInterval)
	defer ticker.Stop()

	for {
		entries, err := s.primaryDiscovery().AllServers(ctx)
		if err != nil {
			s.log.WithError(err).Debug("Failed to discover peer servers.")
		} else {
			s.discoveredPeersRefresh(ctx, activePeers, entries)
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			// Cancel all discovered peer connections.
			for _, peer := range activePeers {
				peer.cancel()
			}
			return
		}
	}
}

// discoveredPeer is a peer link that the discovery's server list started.
type discoveredPeer struct {
	addr   string
	cancel context.CancelFunc
}

// discoveredPeersRefresh starts a link to each newly listed server. A peer that moved
// or left is dropped, unless its link works: a discovery may lose entries for a while.
func (s *Server) discoveredPeersRefresh(ctx context.Context, active map[cipher.PubKey]discoveredPeer, entries []*disc.Entry) {
	listed := make(map[cipher.PubKey]string, len(entries))
	for _, entry := range entries {
		if entry.Static != s.pk && entry.Server != nil && entry.Server.Address != "" {
			listed[entry.Static] = entry.Server.Address
		}
	}
	for pk, peer := range active {
		s.peerSessionsMx.Lock()
		_, linked := s.peerSessions[pk]
		stale := !linked && listed[pk] != peer.addr
		if stale {
			delete(s.peerPKs, pk)
		}
		s.peerSessionsMx.Unlock()
		if stale {
			peer.cancel()
			delete(active, pk)
		}
	}
	for pk, addr := range listed {
		s.peerSessionsMx.Lock()
		_, known := s.peerPKs[pk]
		s.peerPKs[pk] = struct{}{}
		s.peerSessionsMx.Unlock()
		if known { // a configured peer, or one linked already
			continue
		}
		peerCtx, peerCancel := context.WithCancel(ctx) //nolint:gosec
		active[pk] = discoveredPeer{addr: addr, cancel: peerCancel}
		s.wg.Go(func() {
			s.maintainPeerConnection(peerCtx, PeerEntry{PK: pk, Addr: addr})
		})
	}
}

func (s *Server) maintainPeerConnection(ctx context.Context, peer PeerEntry) {
	log := s.log.WithField("peer_pk", peer.PK).WithField("peer_addr", peer.Addr)
	bo := 5 * time.Second

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		default:
		}

		log.Info("Dialing peer server...")
		conn, err := net.DialTimeout("tcp", peer.Addr, 10*time.Second)
		if err != nil {
			log.WithError(err).Warn("Failed to dial peer server.")
			select {
			case <-time.After(bo):
			case <-ctx.Done():
				return
			}
			if bo < time.Minute {
				bo = time.Duration(float64(bo) * 1.5)
			}
			continue
		}
		// TCP_NODELAY on the server↔server peer link. Same rationale
		// as the visor↔server side: small interactive payloads
		// routed across the dmsg mesh shouldn't pay 40–200ms of
		// Nagle batching at each hop.
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			setTCPNoDelay(tcpConn)
		}

		ses := new(SessionCommon)
		if err := ses.initClient(&s.EntityCommon, conn, peer.PK); err != nil {
			log.WithError(err).Warn("Peer noise handshake failed.")
			conn.Close() //nolint:errcheck,gosec
			select {
			case <-time.After(bo):
			case <-ctx.Done():
				return
			}
			if bo < time.Minute {
				bo = time.Duration(float64(bo) * 1.5)
			}
			continue
		}

		ses.sm.mutx.Lock()
		ses.sm.yamux, err = yamux.Client(conn, YamuxConfig())
		if err != nil {
			ses.sm.mutx.Unlock()
			log.WithError(err).Warn("Peer yamux setup failed.")
			conn.Close() //nolint:errcheck,gosec
			select {
			case <-time.After(bo):
			case <-ctx.Done():
				return
			}
			continue
		}
		ses.sm.addr = ses.sm.yamux.RemoteAddr()
		ses.peer.Store(true)
		ses.sm.mutx.Unlock()

		s.peerSessionsMx.Lock()
		s.peerSessions[peer.PK] = ses
		s.peerSessionsMx.Unlock()

		log.Info("Connected to peer server.")
		connectedAt := time.Now()

		// Announce ourselves as a forwardable peer over this outbound
		// link so we (and, for a non-public server, our clients) become
		// reachable inbound: the remote files this session in its peer
		// set and forwards client streams back down it. Always on.
		if aErr := s.sendPeerAnnounce(ses); aErr != nil {
			log.WithError(aErr).Warn("Failed to announce as peer.")
		} else {
			log.Info("Announced as forwardable peer.")
		}

		// Serve the outbound peer session so forwarded streams arriving
		// on it (the reverse path: the remote pushing a client stream
		// back down this link to one of our local clients) are accepted
		// and bridged. Without this the outbound link is send-only and
		// the reverse path cannot be received. Serve returns when the
		// session closes, which then triggers a reconnect.
		srvSes := ServerSession{SessionCommon: ses, m: s.m}
		serveDone := make(chan struct{})
		go func() {
			srvSes.Serve()
			close(serveDone)
		}()

		// Block until the session closes, the context is done, or shutdown.
		select {
		case <-ctx.Done():
		case <-s.done:
		case <-serveDone:
		}

		// Clean up. Identity-checked delete: an inbound PeerAnnounce from
		// the same PK (addAcceptedPeerSession) may have replaced our
		// outbound session in the map. Deleting by PK alone would then
		// evict that live successor — matching the identity-checked
		// deletes used everywhere else (handleSession, delSession).
		s.peerSessionsMx.Lock()
		if s.peerSessions[peer.PK] == ses {
			delete(s.peerSessions, peer.PK)
		}
		s.peerSessionsMx.Unlock()
		ses.Close() //nolint:errcheck,gosec
		// Pace the redial. A session that lived a while earned an immediate
		// retry at the base delay; one that died young (the remote closed it
		// right after the handshake) backs off, so a broken pair costs a
		// handshake a minute rather than several a second.
		if time.Since(connectedAt) >= peerSessionHealthyAfter {
			bo = 5 * time.Second
		}
		log.WithField("lived", time.Since(connectedAt).Round(time.Second)).
			WithField("redial_in", bo).Info("Peer session closed, will reconnect.")
		select {
		case <-time.After(bo):
		case <-ctx.Done():
			return
		case <-s.done:
			return
		}
		if time.Since(connectedAt) < peerSessionHealthyAfter && bo < time.Minute {
			bo = time.Duration(float64(bo) * 1.5)
		}
	}
}

// peerSessionHealthyAfter is how long a peer session must have lived for its
// close to be treated as ordinary (redial at the base delay) rather than as a
// rejection worth backing off from.
const peerSessionHealthyAfter = 30 * time.Second

// isPeerPK returns true if the given PK is a known peer server.
func (s *Server) isPeerPK(pk cipher.PubKey) bool {
	s.peerSessionsMx.Lock()
	_, ok := s.peerPKs[pk]
	s.peerSessionsMx.Unlock()
	return ok
}

// isStaticPeer reports whether pk is a peer this server was configured with.
func (s *Server) isStaticPeer(pk cipher.PubKey) bool {
	for _, p := range s.peers {
		if p.PK == pk {
			return true
		}
	}
	return false
}

// sessionFilingWait bounds how long an accepted session from a server key
// waits for its first stream before it is filed as before.
const sessionFilingWait = 5 * time.Second

// fileSession puts an accepted session in the session map. A session from a
// key that also runs a dmsg server is held back until its first stream shows
// what it is. A visor serving dmsg in process connects under one key both as
// a client and as that server's peer link, and filing both under the key made
// each replace and close the other, so neither stayed up. A peer link
// announces itself and is kept only as a peer. A request from the session's
// own key is a client and stops being treated as a peer. Anything else, or no
// stream within sessionFilingWait, is filed as it always was.
func (s *Server) fileSession(ctx context.Context, dSes *SessionCommon) {
	if !dSes.peer.Load() || s.isStaticPeer(dSes.RemotePK()) {
		s.setSession(ctx, dSes)
		return
	}
	dSes.filing = &sessionFiling{file: func(kind filingKind) {
		switch kind {
		case notFiled:
			return
		case filedClient:
			dSes.peer.Store(false)
		}
		s.setSession(ctx, dSes)
	}}
	time.AfterFunc(sessionFilingWait, func() {
		// The key's peer link announces itself at once, so a quiet session
		// beside an announced link is the client.
		s.peerSessionsMx.Lock()
		link, ok := s.peerSessions[dSes.RemotePK()]
		s.peerSessionsMx.Unlock()
		if ok && link != dSes {
			dSes.settleFiling(filedClient)
			return
		}
		dSes.settleFiling(filedAsBefore)
	})
}

// sendPeerAnnounce opens a stream on the given (outbound) peer session,
// sends a signed PeerAnnounce, and waits for the remote's ack. Sent on
// every outbound peer link (peer relaying is always on), so the server —
// and a non-public server's clients — become reachable inbound.
func (s *Server) sendPeerAnnounce(ses *SessionCommon) error {
	ann := &PeerAnnounce{Timestamp: time.Now().UnixNano(), SrcPK: s.pk}
	obj, err := MakeSignedPeerAnnounce(ann, s.sk)
	if err != nil {
		return err
	}
	// Peer sessions are always yamux (maintainPeerConnection never uses smux).
	str, err := ses.sm.yamux.OpenStream()
	if err != nil {
		return err
	}
	defer str.Close()                                     //nolint:errcheck,gosec
	_ = str.SetDeadline(time.Now().Add(HandshakeTimeout)) //nolint:errcheck
	if err := ses.writeObject(str, obj); err != nil {
		return err
	}
	respObj, err := ses.readObject(str)
	if err != nil {
		return err
	}
	resp, err := respObj.ObtainStreamResponse()
	if err != nil {
		return err
	}
	if !resp.Accepted {
		return errors.New("peer announcement not accepted by remote")
	}
	return nil
}

// addAcceptedPeerSession files an announced inbound session as a
// forwardable peer: marks it peer, records the PK in peerPKs (so a
// reconnect classifies consistently), and inserts it into peerSessions
// so forwardViaPeer routes client streams down it. The reverse-path
// enabler for non-public servers; called via the promoteToPeerFunc hook
// from serveStream when an inbound announcement is accepted.
func (s *Server) addAcceptedPeerSession(remotePK cipher.PubKey, ses *SessionCommon) {
	s.peerSessionsMx.Lock()
	ses.peer.Store(true)
	s.peerPKs[remotePK] = struct{}{}
	s.peerSessions[remotePK] = ses
	s.peerSessionsMx.Unlock()
	s.log.WithField("peer_pk", remotePK).
		Info("Accepted inbound peer announcement; session is now forwardable.")
}

// ServeQUIC, quicPeerPK and handleQUICConn (the server-side dmsg-over-QUIC
// listener + handlers) live in quic_native.go (//go:build !tinygo) — they pull
// in quic-go, which does not compile under TinyGo. A TinyGo build is a client,
// not a server, so they are simply absent there.

// testHookHandleSessionPreMux is a test-only seam: when non-nil it is invoked
// inside handleSession after the awaitDone shutdown-guard goroutine is spawned
// but BEFORE the stream mux is installed — exactly the shutdown-during-setup
// race window closed by the isClosed(s.done) re-check after setSession. Always
// nil in production; set only by TestServer_CloseDuringSessionSetup.
var testHookHandleSessionPreMux func(*Server)

func (s *Server) handleSession(conn net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			s.log.WithField("panic", r).
				WithField("remote_tcp", conn.RemoteAddr()).
				Error("Recovered from panic in handleSession, connection will be closed")
			if err := conn.Close(); err != nil {
				s.log.WithError(err).Warn("Failed to close connection after panic recovery")
			}
		}
	}()

	log := s.log.WithField("remote_tcp", conn.RemoteAddr())

	dSes, err := makeServerSession(s.m, &s.EntityCommon, conn)
	if err != nil {
		log.WithError(err).Warn("Failed to create server session")
		if err := conn.Close(); err != nil {
			log.WithError(err).Warn("On handleSession() failure, close connection resulted in error.")
		}
		return
	}
	log = log.WithField("remote_pk", dSes.RemotePK())
	conn = dSes.GetConn() // may carry bytes buffered during the handshake

	// Mark session as peer if remote PK is a known peer server.
	if s.isPeerPK(dSes.RemotePK()) {
		dSes.peer.Store(true)
		log.Info("Started peer server session.")
	} else {
		log.Debug("Started session.")
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		awaitDone(ctx, s.done)
		log.WithError(dSes.Close()).Debug("Stopped session.")
	}()

	if hook := testHookHandleSessionPreMux; hook != nil {
		hook(s)
	}

	// The stream mux is yamux: a client takes smux only when its server's
	// entry advertises it (client_sessions.go), and this server never does.
	dSes.sm.mutx.Lock()
	dSes.sm.yamux, err = yamux.Server(conn, YamuxConfig())
	if err != nil {
		dSes.sm.mutx.Unlock()
		conn.Close() //nolint:errcheck,gosec
		cancel()
		return
	}
	dSes.sm.addr = dSes.sm.yamux.RemoteAddr()
	log.Debugf("yamux stream session initial for %s", dSes.RemotePK().String())
	dSes.sm.mutx.Unlock()

	// Newest-session-wins: setSession always installs this session
	// (replacing and closing any stale predecessor), so always serve it.
	s.fileSession(ctx, dSes.SessionCommon)

	// Shutdown-race guard. The awaitDone goroutine spawned above closes this
	// session when s.done fires — but SessionCommon.Close only closes a stream
	// mux that is already installed. If Close() fired DURING setup (between that
	// goroutine spawning and the yamux/smux being set a few lines up), it ran
	// dSes.Close() as a no-op and exited, leaving this session unguarded:
	// dSes.Serve would then block on AcceptStream forever and hang Close()'s
	// s.wg.Wait() — the deadlock seen when two peered servers are closed in
	// sequence, since the mesh continually re-dials peer sessions. Now that the
	// mux exists, re-check and close so Serve returns immediately. (A close that
	// races in AFTER this check is still handled by the awaitDone goroutine,
	// which by then is guarding a fully-installed session.)
	if isClosed(s.done) {
		_ = dSes.Close() //nolint:errcheck,gosec
	}

	dSes.Serve()
	dSes.settleFiling(notFiled)

	// If this inbound session was promoted to a forwardable peer (an
	// accepted PeerAnnounce from a non-public server), drop it from the
	// peer set on close — identity-checked so a fresh reconnect that
	// already replaced us is not evicted. A statically-configured peer's
	// inbound session is peer too but is NOT in peerSessions (only the
	// outbound dial is), so the identity check makes this a no-op there.
	if dSes.peer.Load() {
		s.peerSessionsMx.Lock()
		if s.peerSessions[dSes.RemotePK()] == dSes.SessionCommon {
			delete(s.peerSessions, dSes.RemotePK())
		}
		s.peerSessionsMx.Unlock()
	}

	// Identity-checked: only remove the map entry if it is still THIS
	// session. setSession may have already replaced us with a fresh
	// reconnect (newest-session-wins); deleting by PK alone would evict
	// that live successor.
	s.delSession(ctx, dSes.RemotePK(), dSes.SessionCommon)
	cancel()
}
