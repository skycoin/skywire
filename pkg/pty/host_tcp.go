// Package pty pkg/pty/host_tcp.go c3-vis-pty
// Direct TCP entry point for dmsgpty (Dmsgpty.SshListen). The client pins the server PK in
// an XK noise handshake and the client PK is checked against the dmsgpty whitelist.
package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// tcpHandshakeTimeout bounds the XK noise handshake, so a silent client costs at most this
// long.
const tcpHandshakeTimeout = 10 * time.Second

// ListenAndServeTCP serves dmsgpty on raw TCP, gated by the same whitelist as dmsg. It
// blocks until ctx ends, returning nil, or the listener fails.
func (h *Host) ListenAndServeTCP(ctx context.Context, addr string, localPK cipher.PubKey, localSK cipher.SecKey) error {
	if addr == "" {
		return errors.New("pty: ListenAndServeTCP: empty addr")
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("dmsgpty: tcp listen %s: %w", addr, err)
	}

	log := logging.MustGetLogger("dmsg_pty_tcp")
	// dmsgC is nil in --no-dmsg mode (standalone TCP-only host); skip
	// the master-logger lookup in that case rather than NPE-ing.
	if h.dmsgC != nil {
		if masterLogger := h.dmsgC.MasterLogger(); masterLogger != nil {
			log = masterLogger.PackageLogger("dmsg_pty_tcp")
		}
	}
	log.WithField("addr", lis.Addr().String()).Info("Direct-TCP dmsgpty listener bound.")

	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck
	}()

	mux := dmsgEndpoints(h)
	var backoff netutil.AcceptBackoff
	for {
		conn, err := lis.Accept()
		if err != nil {
			if errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
				log.Debug("dmsgpty-tcp: cleanly stopped serving.")
				return nil
			}
			if backoff.Retry(err) {
				log.WithError(err).Warn("dmsgpty-tcp: temporary accept error, continuing...")
				continue
			}
			log.WithError(err).Error("dmsgpty-tcp: permanent accept error.")
			return err
		}
		backoff.Reset()
		go h.handleTCPConn(ctx, log, &mux, conn, localPK, localSK)
	}
}

// handleTCPConn runs noise, authorize and serve for one conn, in its own goroutine so a slow
// handshake does not block accepts.
func (h *Host) handleTCPConn(
	ctx context.Context,
	parentLog logging.FieldLogger,
	mux *hostMux,
	conn net.Conn,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) {
	h.serveTCPConn(ctx, parentLog, mux, conn, localPK, localSK)
}

// ServeAcceptedTCP serves one already accepted TCP conn and returns when the session ends,
// for one process per session as with sshd socket activation.
func (h *Host) ServeAcceptedTCP(
	ctx context.Context,
	conn net.Conn,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) {
	log := logging.MustGetLogger("dmsg_pty_tcp")
	if h.dmsgC != nil {
		if masterLogger := h.dmsgC.MasterLogger(); masterLogger != nil {
			log = masterLogger.PackageLogger("dmsg_pty_tcp")
		}
	}
	mux := dmsgEndpoints(h)
	h.serveTCPConn(ctx, log, &mux, conn, localPK, localSK)
}

// serveTCPConn is the per-conn pipeline shared by ListenAndServeTCP and ServeAcceptedTCP.
func (h *Host) serveTCPConn(
	ctx context.Context,
	parentLog logging.FieldLogger,
	mux *hostMux,
	conn net.Conn,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) {
	defer func() { _ = conn.Close() }() //nolint:errcheck

	log := parentLog.WithField("remote_addr", conn.RemoteAddr().String())

	// We are the XK responder and learn the client's static key in the handshake. The deadlines
	// bound an attacker who holds the slot without speaking.
	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   localPK,
		LocalSK:   localSK,
		Initiator: false,
	})
	if err != nil {
		log.WithError(err).Warn("dmsgpty-tcp: noise init failed.")
		return
	}
	rw := noise.NewReadWriter(conn, ns)
	if err := rw.Handshake(tcpHandshakeTimeout); err != nil {
		log.WithError(err).Debug("dmsgpty-tcp: noise handshake failed.")
		return
	}
	// Do not abort if rw.Buffered() is non-zero. The client's first frame may already be
	// buffered, and ReadRawFrame fails closed on garbage anyway.
	rPK := rw.RemoteStatic()
	log = log.WithField("remote_pk", rPK.String())

	if !h.authorize(log, rPK) {
		// authorize logs the rejection itself; close the wrapped
		// conn so the client gets a read EOF.
		return
	}

	log = log.WithField("conn_id", h.connN.Add(1))
	defer h.connN.Add(-1)
	log.Debug("dmsgpty-tcp: stream accepted.")

	nc := &noiseNetConn{Conn: conn, rw: rw, rPK: rPK}
	// The handlers read the remote key from ctx for its KeyAccess limits.
	h.serveConn(withRemotePK(ctx, rPK), log, mux, nc)
}

// noiseNetConn adapts a noise.ReadWriter to net.Conn. RemoteAddr is dmsg-shaped so code that
// extracts the PK from the address keeps working.
type noiseNetConn struct {
	net.Conn // for LocalAddr / Close / Set*Deadline. Read/Write below override.
	rw       *noise.ReadWriter
	rPK      cipher.PubKey
}

// Read pulls plaintext bytes from the noise layer.
func (c *noiseNetConn) Read(p []byte) (int, error) { return c.rw.Read(p) }

// Write pushes plaintext bytes through the noise layer.
func (c *noiseNetConn) Write(p []byte) (int, error) { return c.rw.Write(p) }

// RemoteAddr returns a TCPNoiseAddr with the handshake-derived peer PK and the TCP address.
func (c *noiseNetConn) RemoteAddr() net.Addr {
	return TCPNoiseAddr{TCP: c.Conn.RemoteAddr(), PK: c.rPK}
}

// TCPNoiseAddr is the RemoteAddr of a dmsgpty TCP conn. PK is the peer's static key verified
// by the noise handshake.
type TCPNoiseAddr struct {
	TCP net.Addr
	PK  cipher.PubKey
}

// Network returns the underlying TCP network ("tcp" / "tcp4" / "tcp6").
func (a TCPNoiseAddr) Network() string { return a.TCP.Network() }

// String returns `<pk>@<ip:port>` so log lines identify the peer.
func (a TCPNoiseAddr) String() string {
	return fmt.Sprintf("%s@%s", a.PK.String(), a.TCP.String())
}
