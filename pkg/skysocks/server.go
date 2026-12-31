// Package skysocks pkg/skysocks/server.go c4-app-proxy
package skysocks

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"

	ipc "github.com/0magnet/golang-ipc"
	"github.com/0magnet/yamux"
	"github.com/armon/go-socks5"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Server implements multiplexing proxy server using yamux.
type Server struct {
	appCl     *app.Client
	sMu       sync.Mutex
	socks     *socks5.Server
	listener  net.Listener
	closed    atomic.Uint32
	whitelist map[cipher.PubKey]struct{}
	useWL     bool
}

// ServerOption configures a Server at construction.
type ServerOption func(*socks5.Config)

// WithDial makes the exit reach its targets through dial instead of the
// network, for a test that runs everything in memory.
func WithDial(dial func(ctx context.Context, network, addr string) (net.Conn, error)) ServerOption {
	return func(c *socks5.Config) { c.Dial = dial }
}

// NewServer constructs a new Server.
func NewServer(whitelist []cipher.PubKey, appCl *app.Client, opts ...ServerOption) (*Server, error) {
	// Give go-socks5 a logger so it does not leak lines to stdout through its default. Cap at
	// Debug, as a failed client-requested dial is routine and not a proxy error.
	cfg := &socks5.Config{
		Logger: logging.NewStdLoggerLevel(logging.MustGetLogger("skysocks"), logging.DebugLevel),
	}
	for _, o := range opts {
		o(cfg)
	}
	s, err := socks5.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("socks5: %w", err)
	}

	wlMap := make(map[cipher.PubKey]struct{})
	for _, pk := range whitelist {
		wlMap[pk] = struct{}{}
	}

	server := &Server{
		appCl:     appCl,
		socks:     s,
		whitelist: wlMap,
		useWL:     len(whitelist) > 0,
	}

	return server, nil
}

// Serve accept connections from listener and serves socks5 proxy for
// the incoming connections.
func (s *Server) Serve(l net.Listener) error {
	s.sMu.Lock()
	s.listener = l
	closed := s.isClosed()
	s.sMu.Unlock()
	if closed {
		return l.Close()
	}

	if s.appCl != nil {
		s.setAppStatus(appserver.AppDetailedStatusRunning)
	}

	for {
		if s.isClosed() {
			return nil
		}

		conn, err := l.Accept()
		if err != nil {
			if s.isClosed() {
				if s.appCl != nil {
					s.appCl.Log().Debugf("Failed to accept skysocks connection, but server is closed: %v", err)
				}
				return nil
			}

			if s.appCl != nil {
				s.appCl.Log().Errorf("Failed to accept skysocks connection: %v", err)
			}

			return fmt.Errorf("accept: %w", err)
		}

		if s.appCl != nil {
			s.appCl.Log().Debug("Accepted new skysocks connection")
		}

		// Check whitelist if enabled
		if s.useWL {
			remotePK, err := s.getRemotePK(conn)
			if err != nil {
				if s.appCl != nil {
					s.appCl.Log().WithError(err).Warn("Failed to get remote PK, rejecting connection")
				}
				_ = conn.Close() //nolint:errcheck
				continue
			}

			if _, allowed := s.whitelist[remotePK]; !allowed {
				if s.appCl != nil {
					s.appCl.Log().WithField("remote_pk", remotePK.Hex()).Warn("Connection rejected: not in whitelist")
				}
				_ = conn.Close() //nolint:errcheck
				continue
			}

			if s.appCl != nil {
				s.appCl.Log().WithField("remote_pk", remotePK.Hex()).Debug("Whitelisted connection accepted")
			}
		}

		sessionCfg := yamux.DefaultConfig()
		sessionCfg.EnableKeepAlive = false
		sessionCfg.MaxStreamWindowSize = muxStreamWindowBytes
		// Same raised write timeout as the client (see muxConnWriteTimeout). At yamux's 10s
		// default the server reset saturated downloads.
		sessionCfg.ConnectionWriteTimeout = muxConnWriteTimeout
		session, err := yamux.Server(conn, sessionCfg)
		if err != nil {
			return fmt.Errorf("yamux server failure: %w", err)
		}

		go s.serveSession(session)
	}
}

// serveSession hands each stream to the handler its first byte names. Peek only one byte,
// since a SOCKS5 client may send just its 3-byte greeting and wait, which would deadlock.
func (s *Server) serveSession(session net.Listener) {
	var probing atomic.Bool
	for {
		stream, err := session.Accept()
		if err != nil {
			if !s.isClosed() && s.appCl != nil {
				s.appCl.Log().Debugf("skysocks session ended: %v", err)
			}
			return
		}
		go s.serveStream(stream, &probing)
	}
}

// serveStream dispatches one stream on its first byte. probing is the session's speed probe.
func (s *Server) serveStream(stream net.Conn, probing *atomic.Bool) {
	var first [1]byte
	if _, err := io.ReadFull(stream, first[:]); err != nil {
		stream.Close() //nolint:errcheck,gosec // nothing was ever served on it
		return
	}

	if first[0] == udpMagic[0] {
		defer stream.Close() //nolint:errcheck,gosec // the relay owns the stream
		if err := readUDPRelayPreamble(stream); err != nil {
			if s.appCl != nil {
				s.appCl.Log().Debugf("skysocks: rejected a UDP relay stream: %v", err)
			}
			return
		}
		serveUDPRelay(stream, s.appCl)
		return
	}

	if first[0] == speedProbeMagic[0] {
		defer stream.Close() //nolint:errcheck,gosec // the answer ends with the stream
		if err := serveSpeedProbe(stream, probing); err != nil && s.appCl != nil {
			s.appCl.Log().Debugf("skysocks: speed probe ended: %v", err)
		}
		return
	}

	// An ordinary SOCKS5 session. The byte already read is put back in
	// front of the stream so the SOCKS5 server sees the greeting whole.
	if err := s.socks.ServeConn(&prefixConn{Conn: stream, prefix: first[:]}); err != nil && s.appCl != nil {
		s.appCl.Log().Debugf("skysocks: stream ended: %v", err)
	}
}

// prefixConn is a net.Conn whose first reads return prefix before the
// underlying connection's own bytes.
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (p *prefixConn) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		return n, nil
	}
	return p.Conn.Read(b)
}

// CloseWrite sends the origin's end of data as a FIN, or EOF-delimited clients hang.
// go-socks5 needs the method, and yamux Close is the half close. A real CloseWrite wins.
func (p *prefixConn) CloseWrite() error {
	if cw, ok := p.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return p.Conn.Close()
}

// getRemotePK extracts the remote public key from the connection
func (s *Server) getRemotePK(conn net.Conn) (cipher.PubKey, error) {
	// Try direct type assertion first (app framework connections already use appnet.Addr)
	if rAddr, ok := conn.RemoteAddr().(appnet.Addr); ok {
		return rAddr.PubKey, nil
	}

	// Fall back to ConvertAddr for other connection types (dmsg, routing)
	addr, err := appnet.ConvertAddr(conn.RemoteAddr())
	if err != nil {
		return cipher.PubKey{}, fmt.Errorf("failed to get remote address: %w", err)
	}

	return addr.PubKey, nil
}

// ListenIPC starts named-pipe based connection server for windows or unix socket in Linux/Mac
func (s *Server) ListenIPC(client *ipc.Client) {
	if s.appCl == nil {
		return
	}
	listenIPC(client, skyenv.SkysocksName, s.appCl.Log(), func() {
		client.Close()
		if err := s.Close(); err != nil {
			s.appCl.Log().Errorf("Error closing skysocks server: %v", err)
			os.Exit(1)
		}
	})
}

func (s *Server) setAppStatus(status appserver.AppDetailedStatus) {
	if err := s.appCl.SetDetailedStatus(string(status)); err != nil {
		s.appCl.Log().Errorf("Failed to set status %v: %v", status, err)
	}
}

// Close implement io.Closer.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}

	defer s.sMu.Unlock()
	s.sMu.Lock()
	s.close()
	if s.listener == nil {
		return nil // Serve closes it
	}
	return s.listener.Close()
}

func (s *Server) close() {
	s.closed.Store(1)
}

func (s *Server) isClosed() bool {
	return s.closed.Load() != 0
}

// Public returns true if whitelist is not enabled (server is public)
func (s *Server) Public() bool {
	return !s.useWL
}
