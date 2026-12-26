// Package tcpnoise pkg/dmsg/tcpnoise/tcpnoise.go c1-net-dmsg
//
// TCP-direct XK noise connections for apps, without a dmsgpty dependency (#2706). There is no
// discovery, and security relies on pinning the peer PK.
package tcpnoise

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
)

// DialTimeout bounds the underlying TCP dial.
const DialTimeout = 10 * time.Second

// HandshakeTimeout bounds the XK handshake. It is generous for slow first round trips.
const HandshakeTimeout = 10 * time.Second

// Dial connects to addr and runs XK, pinning rPK. Use the visor's SK so allowlists match, as
// ephemeral keys fail against PK-pinned remotes.
func Dial(
	ctx context.Context,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	rPK cipher.PubKey,
) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: DialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("tcpnoise: dial %s: %w", addr, err)
	}

	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   localPK,
		LocalSK:   localSK,
		RemotePK:  rPK,
		Initiator: true,
	})
	if err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("tcpnoise: noise init: %w", err)
	}
	rw := noise.NewReadWriter(conn, ns)
	if err := rw.Handshake(HandshakeTimeout); err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("tcpnoise: handshake (server pinned to %s): %w", rPK, err)
	}
	return &Conn{Conn: conn, rw: rw, rPK: rPK}, nil
}

// Accept runs the XK responder and returns the conn and remote PK, which the caller should
// whitelist before serving. On failure raw is closed.
func Accept(
	raw net.Conn,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) (net.Conn, cipher.PubKey, error) {
	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   localPK,
		LocalSK:   localSK,
		Initiator: false,
	})
	if err != nil {
		_ = raw.Close() //nolint:errcheck,gosec
		return nil, cipher.PubKey{}, fmt.Errorf("tcpnoise: noise init: %w", err)
	}
	rw := noise.NewReadWriter(raw, ns)
	if err := rw.Handshake(HandshakeTimeout); err != nil {
		_ = raw.Close() //nolint:errcheck,gosec
		return nil, cipher.PubKey{}, fmt.Errorf("tcpnoise: handshake: %w", err)
	}
	rPK := rw.RemoteStatic()
	return &Conn{Conn: raw, rw: rw, rPK: rPK}, rPK, nil
}

// Conn is a net.Conn whose Read and Write go through noise.ReadWriter. rPK is the peer's
// static key from the handshake.
type Conn struct {
	net.Conn // for LocalAddr / Close / Set*Deadline
	rw       *noise.ReadWriter
	rPK      cipher.PubKey
}

// Read pulls plaintext bytes from the noise layer.
func (c *Conn) Read(p []byte) (int, error) { return c.rw.Read(p) }

// Write seals plaintext bytes via the noise layer.
func (c *Conn) Write(p []byte) (int, error) { return c.rw.Write(p) }

// RemotePK is the peer's static key, for authorizing it before serving traffic.
func (c *Conn) RemotePK() cipher.PubKey { return c.rPK }
