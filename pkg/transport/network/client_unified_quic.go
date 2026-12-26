// Package network pkg/transport/network/client_unified_quic.go c2-net-transport
//
// sharedQUICMux serves squicr and WebTransport on the one transport_port UDP socket, so one
// port forward works. One listener picks the TLS config by ALPN.
package network

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"sync"

	"github.com/quic-go/quic-go"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyquic"
)

// ALPNs multiplexed on the shared QUIC socket.
const (
	quicALPN = skyquic.NextProto             // "skywire-quic-1" — squicr
	wtALPN   = skyquic.WebTransportNextProto // "h3"             — WebTransport
)

// sharedQUICMux owns one quic.Transport on the unified UDP socket's QUIC demux
// conn and dispatches accepted connections to a per-ALPN handler.
type sharedQUICMux struct {
	tr   *quic.Transport
	conf *quic.Config
	log  *logging.Logger

	mu      sync.Mutex
	handler map[string]func(*quic.Conn) // negotiated ALPN -> handler
	tlsByAL map[string]*tls.Config      // offered ALPN     -> server tls.Config
	lis     *quic.EarlyListener
	closed  bool

	// wt is the one WebTransport server on this socket, built on first use. The visor's WT and a
	// folded dmsg server share it, as both need "h3".
	wtOnce sync.Once
	wt     any
	wtErr  error
}

// newSharedQUICMux prepares a mux over conn, enabling datagrams and stream-reset partial
// delivery, which webtransport-go requires.
func newSharedQUICMux(conn net.PacketConn, log *logging.Logger) *sharedQUICMux {
	return &sharedQUICMux{
		tr: &quic.Transport{Conn: conn},
		conf: &quic.Config{
			// Receive windows: quic-go's 768 KB default connection window caps ONE
			// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
			InitialStreamReceiveWindow:       skyquic.InitialStreamReceiveWindow,
			MaxStreamReceiveWindow:           skyquic.MaxStreamReceiveWindow,
			InitialConnectionReceiveWindow:   skyquic.InitialConnectionReceiveWindow,
			MaxConnectionReceiveWindow:       skyquic.MaxConnectionReceiveWindow,
			EnableDatagrams:                  true,
			EnableStreamResetPartialDelivery: true,
			RequireStreamCreditRelease:       true,
			MaxIdleTimeout:                   quicMaxIdleTimeout,
			KeepAlivePeriod:                  quicKeepAlivePeriod,
		},
		log:     log,
		handler: make(map[string]func(*quic.Conn)),
		tlsByAL: make(map[string]*tls.Config),
	}
}

// register wires an ALPN's TLS config and handler, starting the listener on the first. An
// unregistered ALPN is rejected and the dialer retries.
func (m *sharedQUICMux) register(alpn string, tlsConf *tls.Config, handle func(*quic.Conn)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	m.tlsByAL[alpn] = tlsConf
	m.handler[alpn] = handle
	if m.lis == nil {
		return m.startLocked()
	}
	return nil
}

func (m *sharedQUICMux) startLocked() error {
	base := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		GetConfigForClient: m.getConfigForClient,
	}
	lis, err := m.tr.ListenEarly(base, m.conf)
	if err != nil {
		return fmt.Errorf("sharedQUIC: listen: %w", err)
	}
	m.lis = lis
	go m.acceptLoop()
	return nil
}

// getConfigForClient returns the config for the first offered ALPN that has a handler,
// narrowed to that ALPN.
func (m *sharedQUICMux) getConfigForClient(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, proto := range hello.SupportedProtos {
		if tc, ok := m.tlsByAL[proto]; ok {
			cfg := tc.Clone()
			cfg.NextProtos = []string{proto}
			return cfg, nil
		}
	}
	return nil, fmt.Errorf("sharedQUIC: no registered handler for offered ALPNs %v", hello.SupportedProtos)
}

func (m *sharedQUICMux) acceptLoop() {
	for {
		conn, err := m.lis.Accept(context.Background())
		if err != nil {
			return // listener closed
		}
		alpn := conn.ConnectionState().TLS.NegotiatedProtocol
		m.mu.Lock()
		handle := m.handler[alpn]
		m.mu.Unlock()
		if handle == nil {
			// Unreachable in practice: getConfigForClient only completes a
			// handshake for a registered ALPN.
			conn.CloseWithError(quicErrNoStream, "no handler for negotiated alpn") //nolint:errcheck,gosec
			continue
		}
		go handle(conn)
	}
}

// localAddr is the master socket's address (= transport_port); clients use it to
// advertise/register their shared-socket endpoint with the address resolver.
func (m *sharedQUICMux) localAddr() net.Addr { return m.tr.Conn.LocalAddr() }

// Close stops the shared listener and transport. The underlying packet conn
// (the demux's master socket) is owned by CloseUnifiedUDP, not here.
func (m *sharedQUICMux) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	var err error
	if w, ok := m.wt.(interface{ close() }); ok {
		w.close()
	}
	if m.lis != nil {
		err = m.lis.Close()
	}
	_ = m.tr.Close() //nolint:errcheck
	return err
}

// chanListener is a net.Listener fed by a mux ALPN handler, so acceptTransports works
// unchanged.
type chanListener struct {
	addr  net.Addr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, conns: make(chan net.Conn, 16), done: make(chan struct{})}
}

// push hands an accepted/adapted conn to Accept, dropping it if the listener is
// closed.
func (l *chanListener) push(c net.Conn) {
	select {
	case l.conns <- c:
	case <-l.done:
		c.Close() //nolint:errcheck,gosec
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
