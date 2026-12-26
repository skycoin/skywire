// Package network pkg/transport/network/quic.go c2-net-transport
//
// QUIC transport over quic-go with a skywire-PK-bound TLS identity. One stream is one
// transport, and handshake and noise run over it.
package network

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyquic"
	"github.com/skycoin/skywire/pkg/transport/network/stcp"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	quicMaxIdleTimeout      = 60 * time.Second
	quicKeepAlivePeriod     = 25 * time.Second
	quicStreamAcceptTimeout = 30 * time.Second
)

// quicErrNoStream is the QUIC application error code used when closing a
// connection that never opened (dial side) or yielded (accept side) a stream.
const quicErrNoStream quic.ApplicationErrorCode = 1

type quicClient struct {
	*resolvedClient
	// table pins peer PK to a UDP host:port (transport.quic_table), consulted before AR. Nil
	// means AR only.
	table stcp.PKTable
	port  int
	// sharedConn, if set, is the unified port's QUIC demux conn to listen on. The demux owns the
	// socket's lifecycle.
	sharedConn net.PacketConn
	// mux, if set, is the shared QUIC mux on which squicr registers its ALPN beside
	// WebTransport.
	mux      *sharedQUICMux
	udpConn  net.PacketConn
	listener *quic.Listener
	tlsCert  tls.Certificate
	qconf    *quic.Config
}

// makeQuicClient is the build-tagged QUIC constructor. TinyGo returns unsupported, so
// browsers never pull in quic-go.
func makeQuicClient(resolved *resolvedClient, port int) (Client, error) { //nolint:unparam // error is for build-tag parity with the tinygo stub
	return newQuic(resolved, port), nil
}

func newQuic(resolved *resolvedClient, port int) Client {
	client := &quicClient{resolvedClient: resolved, port: port}
	client.netType = types.QUIC
	return client
}

// tableAddr looks up rPK's static address. Guard the nil table, or calling it panics.
func (c *quicClient) tableAddr(rPK cipher.PubKey) (string, bool) {
	if c.table == nil {
		return "", false
	}
	return c.table.Addr(rPK)
}

// quicStreamConn adapts a QUIC stream and its connection to net.Conn. Close tears down the
// whole connection, one per transport.
type quicStreamConn struct {
	*quic.Stream
	conn    *quic.Conn
	udpConn net.PacketConn // non-nil on the dial side (per-dial ephemeral socket)
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// WriteDatagram and ReadDatagram make quicStreamConn a DatagramConn (RFC 9221). The channel
// is below noise, so it is captured before wrapping.
func (c *quicStreamConn) WriteDatagram(b []byte) error {
	return c.conn.SendDatagram(b)
}

func (c *quicStreamConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	return c.conn.ReceiveDatagram(ctx)
}

// compile-time assertion that *quicStreamConn provides the native datagram channel.
var _ DatagramConn = (*quicStreamConn)(nil)

// rawConnDetails adds the peer's TLS cert fingerprint and ALPN to ConnDetails. Only public
// data is read.
func (c *quicStreamConn) rawConnDetails(d *ConnDetails) {
	if c.conn == nil {
		return
	}
	tlsState := c.conn.ConnectionState().TLS
	d.ALPN = tlsState.NegotiatedProtocol
	if len(tlsState.PeerCertificates) > 0 {
		sum := sha256.Sum256(tlsState.PeerCertificates[0].Raw)
		d.TLSCertSHA256 = hex.EncodeToString(sum[:])
	}
	s := c.conn.ConnectionStats()
	d.Link = &LinkStats{
		SRTTMs:    durationMs(s.SmoothedRTT),
		MinRTTMs:  durationMs(s.MinRTT),
		CwndBytes: s.CongestionWindow,
		Loss:      newLinkLoss(s.PacketsSent, s.PacketsLost, s.BytesLost),
	}
}

func (c *quicStreamConn) Close() error {
	_ = c.Stream.Close() //nolint:errcheck,gosec // half-close the stream, then the conn
	err := c.conn.CloseWithError(0, "closed")
	if c.udpConn != nil {
		c.udpConn.Close() //nolint:errcheck,gosec
	}
	return err
}

// quicListener adapts a *quic.Listener to net.Listener. Streams are accepted per connection,
// so a silent peer cannot stall the accept loop.
type quicListener struct {
	lis   *quic.Listener
	conns chan net.Conn
	slots chan struct{}
	done  chan struct{}
	wg    sync.WaitGroup
	// accepted counts the conns taken off the quic-go listener.
	accepted atomic.Int64
	log      *logging.Logger
}

// maxPendingQUICConns caps conns waiting for a stream or Accept. Past it quic-go's queue
// refuses handshakes.
const maxPendingQUICConns = 64

func newQuicListener(lis *quic.Listener, log *logging.Logger) *quicListener {
	return newQuicListenerCap(lis, log, maxPendingQUICConns)
}

// newQuicListenerCap is newQuicListener with room for pending conns.
func newQuicListenerCap(lis *quic.Listener, log *logging.Logger, pending int) *quicListener {
	l := &quicListener{
		lis:   lis,
		conns: make(chan net.Conn, 16),
		slots: make(chan struct{}, pending),
		done:  make(chan struct{}),
		log:   log,
	}
	go l.acceptLoop()
	return l
}

func (l *quicListener) acceptLoop() {
	// Close conns only once no handler can still send on it.
	defer func() {
		l.wg.Wait()
		close(l.conns)
	}()
	for {
		select {
		case l.slots <- struct{}{}:
		case <-l.done:
			return
		}
		conn, err := l.lis.Accept(context.Background())
		if err != nil {
			<-l.slots
			return
		}
		l.accepted.Add(1)
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			defer func() { <-l.slots }()
			l.handleConn(conn)
		}()
	}
}

func (l *quicListener) handleConn(conn *quic.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), quicStreamAcceptTimeout)
	defer cancel()
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		conn.CloseWithError(quicErrNoStream, "no stream opened") //nolint:errcheck,gosec
		return
	}
	stream.ReleaseStreamCredit() // see quic_native.go: the shared config requires the release
	select {
	case l.conns <- &quicStreamConn{Stream: stream, conn: conn}:
	case <-l.done:
		conn.CloseWithError(0, "listener closed") //nolint:errcheck,gosec
	}
}

func (l *quicListener) Accept() (net.Conn, error) {
	c, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}

func (l *quicListener) Close() error {
	close(l.done)
	return l.lis.Close()
}

func (l *quicListener) Addr() net.Addr { return l.lis.Addr() }

// Dial implements Client.
func (c *quicClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}
	c.log.Debugf("Dialing PK %v over QUIC", rPK)
	// Resolve from the static PK table first, then AR.
	var conn net.Conn
	var err error
	if addr, ok := c.tableAddr(rPK); ok {
		c.log.Debugf("Resolved PK %v to %s via static QUIC table", rPK, addr)
		conn, err = c.dial(ctx, addr, rPK)
	} else {
		conn, err = c.dialVisor(ctx, rPK, func(ctx context.Context, addr string) (net.Conn, error) {
			return c.dial(ctx, addr, rPK)
		})
	}
	if err != nil {
		return nil, err
	}
	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}

func (c *quicClient) dial(ctx context.Context, addr string, rPK cipher.PubKey) (net.Conn, error) {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("resolve udp addr %q: %w", addr, err)
	}
	c.announceDial(types.QUIC, udpAddr.String())
	// Dial from a fresh ephemeral UDP socket. It works for public peers, with no hole punching
	// yet.
	dialUDP, err := c.socks().ListenPacket("udp", "0.0.0.0:0")
	if err != nil {
		return nil, fmt.Errorf("bind quic dial socket: %w", err)
	}
	tlsConf := quicTLSConfig(c.tlsCert, &rPK, nil) // pin the remote PK at the TLS layer
	qc, err := quic.Dial(ctx, dialUDP, udpAddr, tlsConf, c.qconf)
	if err != nil {
		dialUDP.Close() //nolint:errcheck,gosec
		return nil, err
	}
	stream, err := qc.OpenStreamSync(ctx)
	if err != nil {
		qc.CloseWithError(quicErrNoStream, "open stream") //nolint:errcheck,gosec
		dialUDP.Close()                                   //nolint:errcheck,gosec
		return nil, err
	}
	return &quicStreamConn{Stream: stream, conn: qc, udpConn: dialUDP}, nil
}

// Start implements Client.
func (c *quicClient) Start() error {
	if c.connListener != nil {
		return ErrAlreadyListening
	}
	cert, err := newQUICCertificate(c.PK(), c.SK())
	if err != nil {
		return fmt.Errorf("quic: build identity certificate: %w", err)
	}
	c.tlsCert = cert
	c.qconf = &quic.Config{
		// Receive windows: quic-go's 768 KB default connection window caps ONE
		// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
		InitialStreamReceiveWindow:     skyquic.InitialStreamReceiveWindow,
		MaxStreamReceiveWindow:         skyquic.MaxStreamReceiveWindow,
		InitialConnectionReceiveWindow: skyquic.InitialConnectionReceiveWindow,
		MaxConnectionReceiveWindow:     skyquic.MaxConnectionReceiveWindow,
		EnableDatagrams:                true,
		MaxIdleTimeout:                 quicMaxIdleTimeout,
		KeepAlivePeriod:                quicKeepAlivePeriod,
	}
	go c.serve()
	return nil
}

func (c *quicClient) serve() {
	lis, err := c.listen()
	if err != nil {
		c.log.Errorf("Failed to listen: %v", err)
		return
	}
	c.acceptTransports(lis)
}

// listenShared registers squicr's ALPN on the shared mux and returns a chan-backed listener.
// The AR port is transport_port.
func (c *quicClient) listenShared() (net.Listener, error) {
	addr := c.sharedConn.LocalAddr()
	// Leave c.udpConn nil: the master socket + quic.Transport are owned by the
	// shared mux (closed via CloseUnifiedUDP), not by this client's Close.
	lis := newChanListener(addr)
	srvTLS := quicTLSConfig(c.tlsCert, nil, nil) // accept any valid skywire PK; ALPN skywire-quic-1
	handle := func(conn *quic.Conn) {
		ctx, cancel := context.WithTimeout(context.Background(), quicStreamAcceptTimeout)
		defer cancel()
		stream, err := conn.AcceptStream(ctx)
		if err != nil {
			conn.CloseWithError(quicErrNoStream, "no stream opened") //nolint:errcheck,gosec
			return
		}
		stream.ReleaseStreamCredit() // see quic_native.go: the shared config requires the release
		lis.push(&quicStreamConn{Stream: stream, conn: conn})
	}
	if err := c.mux.register(quicALPN, srvTLS, handle); err != nil {
		return nil, fmt.Errorf("quic: register on shared mux: %w", err)
	}
	_, localPort, err := net.SplitHostPort(addr.String())
	if err != nil {
		return nil, err
	}
	c.log.Debugf("squicr serving on shared transport_port socket %s", localPort)
	go c.bindAndReRegister(localPort)
	return lis, nil
}

func (c *quicClient) listen() (net.Listener, error) {
	if c.sharedConn != nil && c.mux != nil {
		return c.listenShared()
	}
	var udpConn net.PacketConn
	if c.sharedConn != nil {
		// Listen on the shared demux conn, whose lifecycle stays with the demux.
		udpConn = c.sharedConn
	} else {
		var err error
		udpConn, err = listenWithFallback(c.genericClient, &c.port, func(addr string) (net.PacketConn, error) {
			return c.socks().ListenPacket("udp", addr)
		})
		if err != nil {
			return nil, err
		}
	}
	c.udpConn = udpConn

	srvTLS := quicTLSConfig(c.tlsCert, nil, nil) // accept any valid skywire PK
	qlis, err := quic.Listen(udpConn, srvTLS, c.qconf)
	if err != nil {
		udpConn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	c.listener = qlis

	_, localPort, err := net.SplitHostPort(udpConn.LocalAddr().String())
	if err != nil {
		return nil, err
	}
	c.log.Debugf("Successfully bound quic to UDP port %s", localPort)

	// Register with AR in the background with retries. We listen even without it, for
	// direct-address dials.
	go c.bindAndReRegister(localPort)

	return newQuicListener(qlis, c.log), nil
}

func (c *quicClient) bindAndReRegister(port string) {
	bind := func() error { return c.ar.BindQUIC(context.Background(), port) }
	if c.bindUntilBound("QUIC", bind) {
		c.reRegister("QUIC", bind, nil)
	}
}

// Close implements Client. Overrides genericClient.Close to also close the
// underlying UDP socket (quic.Listen does not own the PacketConn).
func (c *quicClient) Close() error {
	err := c.resolvedClient.Close()
	if c.udpConn != nil {
		c.udpConn.Close() //nolint:errcheck,gosec
	}
	return err
}
