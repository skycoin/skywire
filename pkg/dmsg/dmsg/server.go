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

	// Version, when set, is advertised as the entry Version instead of "0.0.1", normally the
	// build version. Nothing checks it.
	Version string

	// AcceptedPeerPKs limits who may announce as a peer. Empty accepts any, and peer relaying
	// cannot be disabled.
	AcceptedPeerPKs []cipher.PubKey

	// MaxPeerLinks bounds concurrent peer sessions, inbound and outbound. Zero uses
	// DefaultMaxPeerLinks.
	MaxPeerLinks int
	// MaxRelayedStreams bounds peer-relayed streams. Zero uses DefaultMaxRelayedStreams. Local
	// bridging does not count.
	MaxRelayedStreams int

	// AcceptRelayedRequests lets a client session carry another key's signed requests (#4484
	// stage 3), charged to relay capacity.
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

	// addr is the advertised TCP address, set once (addrDone then closes). addrV6 is optional,
	// set before Serve (#1525).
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

	// Peer relaying is always on. Announcements are bounded by maxPeerLinks and
	// acceptedPeerPKs.
	acceptedPeerPKs map[cipher.PubKey]struct{} // allowlist; empty = accept any
	maxPeerLinks    int
}

// GeoLookupFunc returns geo data for ip, zero values if non-public or failed, and the
// client then looks it up locally.
type GeoLookupFunc func(ip net.IP) (country, region string, lat, lon float64)

// SetGeoLookup sets the lookup for GeoInfo requests, nil to disable. pkg/geoip is not
// imported here to avoid its 62MB database.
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

	// Peer relaying is always on, bounded by maxPeerLinks and acceptedPeerPKs.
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

// PeerServer reports whether pk is a peer server, not a client, so a visor can count them
// apart.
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

	// Publish in the background, since registration needs servers already accepting. wg-track it
	// so Close joins before delEntry.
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
		// TCP_NODELAY on accepted sessions too, or replies are Nagle-batched.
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
		// Do not hold sessionsMx across this call (see EntityCommon.updateServerEntry).
		return s.updateServerEntry(ctx, s.AdvertisedAddr(), s.AdvertisedAddrV6(), s.maxSessions, s.authPassphrase)
	})
	if err != nil {
		return err
	}

	// wg-track the loop too, added while the parent runs, so Close joins it before delEntry.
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

// AdvertisedAddrV6 returns the optional IPv6 address, possibly empty. It does not block on
// addrDone.
func (s *Server) AdvertisedAddrV6() string {
	return s.addrV6
}

// AddDiscovery adds a discovery, optionally with its own address and PK. Safe before or
// after Serve.
func (s *Server) AddDiscovery(client disc.APIClient, advertisedAddr string, discPK cipher.PubKey) {
	s.addDiscovery(client, advertisedAddr, "", discPK)
}

// AddDiscoveryDualStack is AddDiscovery with an IPv6 address, where empty means v4 only.
func (s *Server) AddDiscoveryDualStack(client disc.APIClient, advertisedAddr, advertisedAddrV6 string, discPK cipher.PubKey) {
	s.addDiscovery(client, advertisedAddr, advertisedAddrV6, discPK)
}

// SetDiscoveryClients swaps endpoint clients, keeping addresses and PKs. It is a no-op
// unless the lengths match.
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

// SetAdvertisedAddrV6 sets the optional IPv6 address. Call before Serve. Empty is a no-op.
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
		// TCP_NODELAY on the peer link too, so each mesh hop is not Nagle-delayed.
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

		// Announce as a forwardable peer so the remote can push client streams back down this link.
		if aErr := s.sendPeerAnnounce(ses); aErr != nil {
			log.WithError(aErr).Warn("Failed to announce as peer.")
		} else {
			log.Info("Announced as forwardable peer.")
		}

		// Serve the outbound peer session so reverse-path streams are accepted. It returns on close,
		// which triggers a reconnect.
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

		// Delete by identity, since an inbound announce may have replaced this session.
		s.peerSessionsMx.Lock()
		if s.peerSessions[peer.PK] == ses {
			delete(s.peerSessions, peer.PK)
		}
		s.peerSessionsMx.Unlock()
		ses.Close() //nolint:errcheck,gosec
		// Back off the redial if the session died young, so a broken pair does not handshake several
		// times a second.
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

// peerSessionHealthyAfter is the lifetime above which a close is ordinary, not a rejection.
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

// fileSession holds back sessions from a key that also runs a server until the first stream
// shows client or peer, so they do not replace each other.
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

// sendPeerAnnounce sends a signed PeerAnnounce on an outbound peer session and awaits the
// ack.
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

// addAcceptedPeerSession files an announced inbound session in peerSessions, so
// forwardViaPeer can use it.
func (s *Server) addAcceptedPeerSession(remotePK cipher.PubKey, ses *SessionCommon) {
	s.peerSessionsMx.Lock()
	ses.peer.Store(true)
	s.peerPKs[remotePK] = struct{}{}
	s.peerSessions[remotePK] = ses
	s.peerSessionsMx.Unlock()
	s.log.WithField("peer_pk", remotePK).
		Info("Accepted inbound peer announcement; session is now forwardable.")
}

// The server-side QUIC code is in quic_native.go (!tinygo). TinyGo builds are clients only.

// testHookHandleSessionPreMux is a test seam in the shutdown-during-setup window. Nil in
// production.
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

	// If Close ran during setup, the guard's Close was a no-op, so re-check now that the mux
	// exists, or Close's wg.Wait hangs.
	if isClosed(s.done) {
		_ = dSes.Close() //nolint:errcheck,gosec
	}

	dSes.Serve()
	dSes.settleFiling(notFiled)

	// Drop a promoted peer session on close, by identity so a reconnect is not evicted.
	if dSes.peer.Load() {
		s.peerSessionsMx.Lock()
		if s.peerSessions[dSes.RemotePK()] == dSes.SessionCommon {
			delete(s.peerSessions, dSes.RemotePK())
		}
		s.peerSessionsMx.Unlock()
	}

	// Delete by identity, so a newer reconnect is not evicted.
	s.delSession(ctx, dSes.RemotePK(), dSes.SessionCommon)
	cancel()
}
