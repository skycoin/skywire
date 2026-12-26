// Package network pkg/transport/network/connection.go c2-net-transport
package network

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const encryptHSTimout = 5 * time.Second

// Transport is a connection between two visors, a net.Conn with skywire-specific methods.
type Transport interface {
	net.Conn
	// LocalPK returns local public key of transport
	LocalPK() cipher.PubKey

	// RemotePK returns remote public key of transport
	RemotePK() cipher.PubKey

	// LocalPort returns local skywire port of transport
	// This is not underlying OS port, but port within skywire network
	LocalPort() uint16

	// RemotePort returns remote skywire port of transport
	// This is not underlying OS port, but port within skywire network
	RemotePort() uint16

	// LocalRawAddr returns local raw network address (not skywire address)
	LocalRawAddr() net.Addr

	// RemoteRawAddr returns remote raw network address (not skywire address)
	RemoteRawAddr() net.Addr

	// Network returns network of transport
	Network() types.Type
}

// DatagramConn carries native unreliable datagrams (QUIC, RFC 9221). Without it the router
// uses the reliable stream.
type DatagramConn interface {
	WriteDatagram(b []byte) error
	ReadDatagram(ctx context.Context) ([]byte, error)
}

type transport struct {
	net.Conn
	lAddr, rAddr  dmsg.Addr
	freePort      func()
	transportType types.Type
	// dgram is the native datagram channel, captured before the stream-only noise wrapper
	// replaces c.Conn. Nil for reliable-only transports.
	dgram DatagramConn
	// rawConn is the pre-noise conn, kept only so ConnDetails can reach concrete types such as
	// QUIC or webrtc.
	rawConn net.Conn
}

// Datagram returns the native datagram channel if supported. pkg/transport type-asserts it,
// so it is not on the Transport interface.
func (c *transport) Datagram() (DatagramConn, bool) {
	return c.dgram, c.dgram != nil
}

// DoHandshake performs given handshake over given raw connection and wraps
// connection in network.Transport. Uses the default handshake.Timeout (10s).
func DoHandshake(rawConn net.Conn, hs handshake.Handshake, netType types.Type, log *logging.Logger) (Transport, error) {
	return DoHandshakeWithTimeout(rawConn, hs, netType, handshake.Timeout, log)
}

// DoHandshakeWithTimeout is DoHandshake with a caller-chosen deadline, for public listeners
// that need one shorter than 10s.
func DoHandshakeWithTimeout(rawConn net.Conn, hs handshake.Handshake, netType types.Type, timeout time.Duration, log *logging.Logger) (Transport, error) {
	return doHandshake(rawConn, hs, netType, timeout, log)
}

// handshake performs given handshake over given raw connection and wraps
// connection in network.transport
func doHandshake(rawConn net.Conn, hs handshake.Handshake, netType types.Type, timeout time.Duration, log *logging.Logger) (*transport, error) {
	lAddr, rAddr, err := hs(rawConn, time.Now().Add(timeout))
	if err != nil {
		if err := rawConn.Close(); err != nil {
			log.WithError(err).Warnf("Failed to close connection")
		}
		return nil, err
	}
	handshakedConn := &transport{Conn: rawConn, rawConn: rawConn, lAddr: lAddr, rAddr: rAddr, transportType: netType}
	return handshakedConn, nil
}

func (c *transport) encrypt(lPK cipher.PubKey, lSK cipher.SecKey, initator bool) error {
	// Capture the QUIC datagram channel before the stream-only noise wrapper replaces c.Conn.
	// Payloads are already end-to-end sealed.
	if dc, ok := c.Conn.(DatagramConn); ok {
		c.dgram = dc
	}

	config := noise.Config{
		LocalPK:   lPK,
		LocalSK:   lSK,
		RemotePK:  c.rAddr.PK,
		Initiator: initator,
	}

	wrappedConn, err := EncryptConn(config, c.Conn)
	if err != nil {
		return fmt.Errorf("encrypt connection to %v@%v: %w", c.rAddr, c.Conn.RemoteAddr(), err)
	}

	c.Conn = wrappedConn
	return nil
}

// debugConn wraps a net.Conn to capture initial bytes for debugging noise handshake failures
type debugConn struct {
	net.Conn
	capturedBuf []byte
}

func newDebugConn(conn net.Conn) *debugConn {
	return &debugConn{Conn: conn}
}

func (d *debugConn) Read(p []byte) (int, error) {
	// No extra buffer: the noise reader above has its own, and this conn stays
	// under it for the life of the transport.
	n, err := d.Conn.Read(p)
	// Capture first 64 bytes for debugging
	if len(d.capturedBuf) < 64 && n > 0 {
		remaining := min(n, 64-len(d.capturedBuf))
		d.capturedBuf = append(d.capturedBuf, p[:remaining]...)
	}
	return n, err
}

func (d *debugConn) capturedData() string {
	if len(d.capturedBuf) == 0 {
		return "(no data captured)"
	}
	hexStr := hex.EncodeToString(d.capturedBuf)
	// Try to show as ASCII if printable
	var ascii strings.Builder
	for _, b := range d.capturedBuf {
		if b >= 32 && b < 127 {
			ascii.WriteByte(b)
		} else {
			ascii.WriteByte('.')
		}
	}
	return fmt.Sprintf("hex=%s ascii=%s", hexStr, ascii.String())
}

// Ensure debugConn implements io.Reader for bufio
var _ io.Reader = (*debugConn)(nil)

// EncryptConn encrypts given connection
func EncryptConn(config noise.Config, conn net.Conn) (net.Conn, error) {
	ns, err := noise.New(noise.HandshakeKK, config)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare stream noise object: %w", err)
	}

	// Wrap connection with debug reader to capture bytes on failure
	dc := newDebugConn(conn)

	wrappedConn, err := noise.WrapConn(dc, ns, encryptHSTimout)
	if err != nil {
		return nil, fmt.Errorf("error performing noise handshake (first bytes: %s): %w", dc.capturedData(), err)
	}

	return wrappedConn, nil
}

// LocalAddr implements net.Conn
func (c *transport) LocalAddr() net.Addr {
	return c.lAddr
}

// RemoteAddr implements net.Conn
func (c *transport) RemoteAddr() net.Addr {
	return c.rAddr
}

// LocalAddr implements net.Conn
func (c *transport) LocalRawAddr() net.Addr {
	return c.Conn.LocalAddr()
}

// RemoteAddr implements net.Conn
func (c *transport) RemoteRawAddr() net.Addr {
	return c.Conn.RemoteAddr()
}

// Close implements net.Conn
func (c *transport) Close() error {
	if c.freePort != nil {
		c.freePort()
	}

	return c.Conn.Close()
}

// LocalPK returns local public key of transport
func (c *transport) LocalPK() cipher.PubKey { return c.lAddr.PK }

// RemotePK returns remote public key of transport
func (c *transport) RemotePK() cipher.PubKey { return c.rAddr.PK }

// LocalPort returns local skywire port of transport
// This is not underlying OS port, but port within skywire network
func (c *transport) LocalPort() uint16 { return c.lAddr.Port }

// RemotePort returns remote skywire port of transport
// This is not underlying OS port, but port within skywire network
func (c *transport) RemotePort() uint16 { return c.rAddr.Port }

// Network returns network of transport
func (c *transport) Network() types.Type { return c.transportType }

// ConnDetails implements ConnDetailer with addresses, the AR-backed flag and whatever rawConn
// adds.
func (c *transport) ConnDetails() ConnDetails {
	d := ConnDetails{ARBackedType: arBackedType(c.transportType)}
	if a := c.RemoteRawAddr(); a != nil {
		d.RemoteAddr = a.String()
	}
	if a := c.LocalRawAddr(); a != nil {
		d.LocalAddr = a.String()
	}
	if rd, ok := c.rawConn.(rawConnDetailer); ok {
		rd.rawConnDetails(&d)
	} else {
		d.Link = linkStats(c.rawConn)
	}
	return d
}
