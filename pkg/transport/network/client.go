// Package network pkg/transport/network/client.go c2-net-transport
package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/soheilhy/cmux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	"github.com/skycoin/skywire/pkg/transport/network/porter"
	"github.com/skycoin/skywire/pkg/transport/network/stcp"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// tcpDialAnnouncer is met by *appevent.Broadcaster. It is local so TinyGo builds do not
// import appevent, which pulls net/rpc.
type tcpDialAnnouncer interface {
	SendTCPDial(ctx context.Context, remoteNet, remoteAddr string)
}

// Client dials remote visors by public key and listens for incoming transports.
type Client interface {
	// Dial remote visor, that is listening on the given skywire port
	Dial(ctx context.Context, remote cipher.PubKey, port uint16) (Transport, error)
	// Start initializes the client and prepares it for listening. It is required
	// to be called to start accepting transports
	Start() error
	// Listen on the given skywire port, possibly several per client. Start must be called to
	// accept.
	Listen(port uint16) (Listener, error)
	// LocalAddr returns the actual network address under which this client listens to
	// new transports
	LocalAddr() (net.Addr, error)
	// PK returns public key of the visor running this client
	PK() cipher.PubKey
	// SK returns secret key of the visor running this client
	SK() cipher.SecKey
	// Close the client, stop accepting transports. Connections returned by the
	// client should be closed manually
	Close() error
	// Type returns skywire network type in which this client operates
	Type() types.Type
}

// ClientFactory is used to create Client instances
// and holds dependencies for different clients
type ClientFactory struct {
	PK         cipher.PubKey
	SK         cipher.SecKey
	ListenAddr string
	PKTable    stcp.PKTable
	// WSTable maps a peer PK to its direct WebSocket (wss://) URL for the WS
	// transport type. Reuses stcp.PKTable (PK→URL); empty/absent disables WS.
	WSTable stcp.PKTable
	// WTTable maps a peer PK to its direct WebTransport endpoint + pinned cert
	// hash for the WT transport type. A nil/absent table disables WT dialing.
	WTTable WTTable
	// QUICTable pins a peer PK to a UDP host:port for QUIC, consulted before AR. Nil means AR
	// only.
	QUICTable stcp.PKTable
	// ICEURLs are the STUN/TURN URLs used for ICE by the WEBRTC transport type
	// (skywire's own STUN, reused from sudph). Empty = host candidates only.
	ICEURLs []string
	// ARClient is the addrresolver.APIClient, typed `any` as addrresolver does not build on
	// TinyGo. Nil is fine for a dmsg-only client.
	ARClient any
	EB       tcpDialAnnouncer
	DmsgC    *dmsg.Client
	MLogger  *logging.MasterLogger
	// OnExternalSTCPR is called on an incoming STCPR from a non-LAN IP, which shows the visor is
	// reachable from the internet.
	OnExternalSTCPR func()

	// Sockets opens the OS sockets of the carriers. Nil means the host's own.
	Sockets Sockets

	// udpDemux holds the shared transport_port *udpDemux after EnableUnifiedUDP, else nil. `any`
	// because the type is !tinygo.
	udpDemux any
	// sharedQUIC holds the *sharedQUICMux that serves squicr and WT on transport_port, `any` for
	// the same reason as udpDemux.
	sharedQUIC any
	// tcpDemux holds the shared transport_port *tcpDemux (cmux) after EnableUnifiedTCP, `any` as
	// for udpDemux.
	tcpDemux any
	// stcprSharedListener and wsSharedListener are the tcpDemux's virtual listeners, set by
	// EnableUnifiedTCP.
	stcprSharedListener *leasedListener
	wsSharedListener    *leasedListener
	// dmsgWSHandler routes dmsg-over-WebSocket. It must be a pointer, as ClientFactory is copied
	// by value and vet cannot catch that for atomic.Value.
	dmsgWSHandler *atomic.Value
	// dmsgSharedListener is the tcpDemux branch carrying dmsg sessions, set
	// only when ShareTCPWithDmsgServer was true at bind time.
	dmsgSharedListener net.Listener
	// ShareTCPWithDmsgServer adds a dmsg branch to the TCP cmux. Set it before enabling the
	// demux, as an unconsumed branch stalls its connections.
	ShareTCPWithDmsgServer bool
	// tcpDefaultDemux means the cmux is the default one on the stcpr port, so stcpr always rides
	// it.
	tcpDefaultDemux bool
}

// MakeClient creates a new client of specified type
func (f *ClientFactory) MakeClient(netType types.Type, port int) (Client, error) {
	log := logging.MustGetLogger(string(netType))
	if f.MLogger != nil {
		log = f.MLogger.PackageLogger(string(netType))
	}

	p := porter.New(porter.MinEphemeral)

	generic := &genericClient{}
	generic.listenStarted = make(chan struct{})
	generic.done = make(chan struct{})
	generic.rebind = make(chan struct{}, 1)
	generic.listeners = make(map[uint16]*listener)
	generic.log = log
	generic.mLog = f.MLogger
	generic.porter = p
	generic.eb = f.EB
	generic.lPK = f.PK
	generic.lSK = f.SK
	generic.listenAddr = f.ListenAddr
	generic.onExternalSTCPR = f.OnExternalSTCPR
	generic.sockets = f.sockets()

	switch netType {
	case types.STCP:
		return newStcp(generic, f.PKTable), nil
	case types.WS:
		wc := newWS(generic, f.WSTable)
		wc.(*wsClient).ar = f.ARClient // native: resolve ws:// from the stcpr AR record
		if f.wsSharedListener != nil { // unified transport port
			wc.(*wsClient).sharedListener = f.wsSharedListener.lease()
			wc.(*wsClient).dmsgWS = f.dmsgWSHandler
		}
		return wc, nil
	case types.WT:
		wc := newWT(generic, f.WTTable)
		wtc := wc.(*wtClient)
		wtc.ar = f.ARClient // native: register/resolve WT endpoint+cert via AR
		// With wt_port 0, WT shares transport_port's UDP socket with squicr by ALPN, so one port
		// forward covers it. Otherwise it has its own port.
		wtc.listenAddr = fmt.Sprintf(":%d", port)
		if port == 0 {
			wtc.sharedQUIC = f.sharedQUIC // nil unless EnableUnifiedUDP ran
		}
		return wc, nil
	case types.WEBRTC:
		// Probe at runtime, as a plain Web Worker has no WebRTC. Refusing here stops autoconnect
		// queueing dials that can only fail.
		if !WebRTCAvailable() {
			return nil, ErrWebRTCUnavailable
		}
		return newWebRTC(generic, f.DmsgC, f.ICEURLs), nil
	case types.DMSG:
		return newDmsgClient(f.DmsgC), nil
	}
	// STCPR, SUDPH and QUIC need AR and raw UDP/TCP, so makeResolvedClient is a stub on TinyGo.
	return f.makeResolvedClient(netType, generic, port)
}

// genericClient holds the common client logic, handshaking raw connections into transports
// and passing incoming ones to the listener for their skywire port.
type genericClient struct {
	lPK        cipher.PubKey
	lSK        cipher.SecKey
	listenAddr string
	netType    types.Type

	log    *logging.Logger
	mLog   *logging.MasterLogger
	porter *porter.Porter
	eb     tcpDialAnnouncer

	sockets Sockets

	connListener    net.Listener
	listeners       map[uint16]*listener
	listenStarted   chan struct{}
	mu              sync.RWMutex
	done            chan struct{}
	closeOnce       sync.Once
	onExternalSTCPR func() // called when external STCPR connection received
	// rebind asks the address resolver loop to re-register now (Rebind).
	rebind chan struct{}
}

// initTransport handshakes over a raw connection to create a skywire transport.
func (c *genericClient) initTransport(ctx context.Context, conn net.Conn, rPK cipher.PubKey, rPort uint16) (*transport, error) {
	lPort, freePort, err := c.porter.ReserveEphemeral(ctx)
	if err != nil {
		return nil, err
	}
	lAddr, rAddr := dmsg.Addr{PK: c.lPK, Port: lPort}, dmsg.Addr{PK: rPK, Port: rPort}
	remoteAddr := conn.RemoteAddr()
	c.log.Debugf("Performing handshake with %v", remoteAddr)
	hs := handshake.InitiatorHandshake(c.lSK, lAddr, rAddr)
	timeout := handshake.Timeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	return c.wrapTransportWithin(timeout, conn, hs, true, freePort)
}

// acceptTransports accepts from lis, handshakes each and passes it to the listener for its
// skywire port.
func (c *genericClient) acceptTransports(lis net.Listener) {
	c.mu.Lock()
	c.connListener = lis
	close(c.listenStarted)
	c.mu.Unlock()
	c.log.Debugf("listening on addr: %v", c.connListener.Addr())

	// Handshake off the accept loop, or one silent peer blocks others until they give up. The
	// semaphore bounds concurrency.
	sem := make(chan struct{}, maxConcurrentHandshakes)
	for {
		conn, err := c.acceptConn()
		if err != nil {
			if c.isClosed() || listenerClosed(err) {
				c.log.Debug("Cleanly stopped serving.")
				return
			}
			// A failed Accept is about the LISTENER, not any one peer: there is
			// no connection to hand off and nothing to retry per-connection.
			c.log.Warnf("failed to accept incoming connection: %v", err)
			if !c.sleep(acceptErrorPause) {
				return
			}
			continue
		}

		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			c.serveConn(conn)
		}()
	}
}

// listenerClosed reports whether a failed Accept means the listener is gone
// for good. A cmux sub-listener closes before the client does on shutdown.
func listenerClosed(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, cmux.ErrListenerClosed) || errors.Is(err, cmux.ErrServerClosed)
}

// maxConcurrentHandshakes bounds handshake goroutines against peers that connect and never
// speak.
const maxConcurrentHandshakes = 128

// acceptConn takes the next raw connection off the listener. It does no
// handshaking — see acceptTransports for why that must not happen here.
func (c *genericClient) acceptConn() (net.Conn, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}
	conn, err := c.connListener.Accept()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// serveConn handshakes one accepted conn on its own goroutine and introduces it to its
// listener, closing it on any error.
func (c *genericClient) serveConn(conn net.Conn) {
	if err := c.handleConn(conn); err != nil {
		if errors.Is(err, io.EOF) || strings.Contains(err.Error(), "encrypt connection to") {
			// The dialer hung up before handshaking, such as a scanner or a timed-out peer. This is
			// constant on public visors, so debug.
			c.log.Debugf("Ignoring likely scanner/dummy connection: %v", err)
			return
		}
		c.log.Warnf("failed to accept incoming connection: %v", err)
	}
}

// wrapTransport performs handshake over provided raw connection and wraps it in
// network.Transport type using the data obtained from handshake process
func (c *genericClient) wrapTransport(rawConn net.Conn, hs handshake.Handshake, initiator bool, onClose func()) (*transport, error) {
	return c.wrapTransportWithin(handshake.Timeout, rawConn, hs, initiator, onClose)
}

func (c *genericClient) wrapTransportWithin(timeout time.Duration, rawConn net.Conn, hs handshake.Handshake, initiator bool, onClose func()) (*transport, error) {
	transport, err := doHandshake(rawConn, hs, c.netType, timeout, c.log)
	if err != nil {
		onClose()
		return nil, err
	}
	transport.freePort = onClose
	c.log.Debugf("Sent handshake to %v, local addr %v, remote addr %v", rawConn.RemoteAddr(), transport.lAddr, transport.rAddr)
	if err := transport.encrypt(c.lPK, c.lSK, initiator); err != nil {
		transport.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return transport, nil
}

// handleConn handshakes a conn and delivers it to the listener for its port. It can block for
// handshake.Timeout, so not on the accept loop.
func (c *genericClient) handleConn(conn net.Conn) error {
	// Set TCP_NODELAY on inbound TCP too, as the dial side does, or interactive streams lag.
	tuneTCPConn(conn)
	remoteAddr := conn.RemoteAddr()
	c.log.Debugf("Accepted connection from %v", remoteAddr)

	// Check for external STCPR connection (for public visor validation)
	if c.netType == types.STCPR && c.onExternalSTCPR != nil {
		if tcpAddr, ok := remoteAddr.(*net.TCPAddr); ok {
			if !isPrivateIP(tcpAddr.IP) {
				c.log.Debugf("Detected external STCPR connection from %v", tcpAddr.IP)
				c.onExternalSTCPR()
			}
		}
	}

	onClose := func() {}
	hs := handshake.ResponderHandshake(handshake.MakeF2PortChecker(c.checkListener))
	wrappedTransport, err := c.wrapTransport(conn, hs, false, onClose)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return err
	}

	lis, err := c.getListener(wrappedTransport.lAddr.Port)
	if err != nil {
		wrappedTransport.Close() //nolint:errcheck,gosec
		return err
	}

	// If introduce fails (e.g., timeout or listener closed), the transport is already closed by introduce()
	return lis.introduce(wrappedTransport)
}

// LocalAddr returns local address. This is network address the client
// listens to for incoming connections, not skywire address
func (c *genericClient) LocalAddr() (net.Addr, error) {
	<-c.listenStarted
	if c.isClosed() {
		return nil, ErrNotListening
	}
	return c.connListener.Addr(), nil
}

// getListener returns listener to specified skywire port
func (c *genericClient) getListener(port uint16) (*listener, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lis, ok := c.listeners[port]
	if !ok {
		return nil, errors.New("not listening on given port")
	}
	return lis, nil
}

func (c *genericClient) checkListener(port uint16) error {
	_, err := c.getListener(port)
	return err
}

// Listen listens on a skywire port, not an OS port. Serve must be called to accept.
func (c *genericClient) Listen(port uint16) (Listener, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}

	ok, freePort := c.porter.Reserve(port)
	if !ok {
		return nil, ErrPortOccupied
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	lAddr := dmsg.Addr{PK: c.lPK, Port: port}
	lis := newListener(lAddr, freePort, c.netType)
	c.listeners[port] = lis

	return lis, nil
}

func (c *genericClient) isClosed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// PK implements interface
func (c *genericClient) PK() cipher.PubKey {
	return c.lPK
}

// SK implements interface
func (c *genericClient) SK() cipher.SecKey {
	return c.lSK
}

// Close implements interface
func (c *genericClient) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)

		c.mu.Lock()
		defer c.mu.Unlock()

		if c.connListener != nil {
			if err := c.connListener.Close(); err != nil {
				c.log.WithError(err).Warnf("Failed to close incoming connection listener")
			}
		}

		for _, lis := range c.listeners {
			if err := lis.Close(); err != nil {
				c.log.WithError(err).WithField("addr", lis.Addr().String()).Warnf("Failed to close listener")
			}
		}
	})

	return nil
}

// Type implements interface
func (c *genericClient) Type() types.Type {
	return c.netType
}

// isPrivateIP checks if an IP address is in a private range
// (RFC1918 for IPv4, RFC4193 for IPv6, plus loopback and link-local)
func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	// Check for loopback
	if ip.IsLoopback() {
		return true
	}
	// Check for link-local
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	// IPv4 private ranges (RFC1918)
	// 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 10 ||
			(ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) ||
			(ip4[0] == 192 && ip4[1] == 168) ||
			(ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127) // CGNAT RFC6598
	}
	// IPv6 private range (fc00::/7)
	if len(ip) == net.IPv6len {
		return ip[0] == 0xfc || ip[0] == 0xfd
	}
	return false
}

// announceDial tells apps such as the VPN client of a direct dial before the first packet, so
// a direct route exists. addr may be host:port or a URL.
func (c *genericClient) announceDial(netType types.Type, addr string) {
	if c.eb == nil || addr == "" {
		return
	}
	c.eb.SendTCPDial(context.Background(), string(netType), addr)
}

// acceptErrorPause keeps an accept that fails at once from using a whole core.
const acceptErrorPause = 200 * time.Millisecond
